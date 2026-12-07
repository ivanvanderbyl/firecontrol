package homekit

import (
	"context"
	"fmt"
	syslog "log"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/brutella/hap"
	"github.com/brutella/hap/accessory"
	"github.com/brutella/hap/characteristic"
	"github.com/brutella/hap/log"
	slogctx "github.com/veqryn/slog-context"

	"github.com/ivanvanderbyl/escea-fireplace/pkg/firecontrol"
	"github.com/pkg/errors"
	"github.com/urfave/cli/v2"
)

type (
	FireplaceController struct {
		fireplace *firecontrol.Fireplace
		accessory *accessory.Thermostat
		queue     chan Envelope
	}

	Instruction interface {
		isInstruction()
	}

	SetTemperatureInstruction struct {
		Temperature int
	}

	SetPowerInstruction struct {
		Power bool
	}

	Envelope struct {
		Instruction  Instruction
		responseChan chan error
	}
)

func (i SetTemperatureInstruction) isInstruction() {}
func (i SetPowerInstruction) isInstruction()       {}

const (
	refreshInterval = 30 * time.Second
	searchInterval  = 10 * time.Second
)

// Flags returns the flags of the start-homekit-accessory command.
func Flags() []cli.Flag {
	return []cli.Flag{
		&cli.IntFlag{
			Name:     "serial",
			Usage:    "Serial number of the fireplace to control. Leave unset to use the only fireplace found on the network",
			Category: "Escea Fireplace Settings",
		},
		&cli.IntFlag{
			Name:     "pin",
			Usage:    "PIN of the fireplace to control, found on the inside of the remote control",
			Category: "Escea Fireplace Settings",
		},
		&cli.StringFlag{
			Name:     "ip",
			Usage:    "IP address of the fireplace. Skips the broadcast search when set",
			Category: "Escea Fireplace Settings",
		},
		&cli.StringFlag{
			Name:     "homekit-pin",
			Usage:    "8-digit setup code to enter in the Home app when adding the accessory",
			Value:    "00102003",
			EnvVars:  []string{"FIRECONTROL_HOMEKIT_PIN"},
			Category: "HomeKit Settings",
		},
		&cli.StringFlag{
			Name:     "data-dir",
			Usage:    "Directory that stores the HomeKit identity and pairings. Keep it stable, or the Home app loses the accessory (default: <user config dir>/firecontrol)",
			EnvVars:  []string{"FIRECONTROL_DATA_DIR"},
			Category: "HomeKit Settings",
		},
		&cli.StringSliceFlag{
			Name:     "interface",
			Usage:    "Network interface to advertise the accessory on, such as eth0. Repeat for several. Default: all",
			Category: "HomeKit Settings",
		},
		&cli.IntFlag{
			Name:     "homekit-port",
			Usage:    "TCP port of the HomeKit accessory server. 0 picks a random port",
			Category: "HomeKit Settings",
		},
	}
}

func AccessoryAction(c *cli.Context) error {
	level := slog.LevelInfo
	if c.Bool("debug") {
		level = slog.LevelDebug
		log.Debug = &log.Logger{Logger: syslog.New(os.Stdout, "HAP ", syslog.LstdFlags|syslog.Lshortfile)}
	}
	slog.SetDefault(slog.New(slogctx.NewHandler(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}), nil)))

	dataDir := c.String("data-dir")
	if dataDir == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			return errors.Wrap(err, "finding a data directory; set --data-dir")
		}
		dataDir = filepath.Join(configDir, "firecontrol")
	}

	ctx, stop := signal.NotifyContext(c.Context, os.Interrupt, syscall.SIGTERM)
	defer stop()

	fireplace, err := findFireplace(ctx, c.String("ip"), uint32(c.Int("serial")), uint16(c.Int("pin")))
	if ctx.Err() != nil {
		return nil // stopped by a signal while searching
	}
	if err != nil {
		return err
	}

	ctx = slogctx.Append(ctx, "ip", fireplace.Addr.IP.String(), "serial", fireplace.Serial)
	controller := &FireplaceController{
		fireplace: fireplace,
		queue:     make(chan Envelope),
	}
	controller.createAccessory(ctx)

	// hap.NewFsStore panics when it cannot create the directory, so create it here.
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return errors.Wrap(err, "creating data directory")
	}
	server, err := hap.NewServer(hap.NewFsStore(dataDir), controller.accessory.A)
	if err != nil {
		return errors.Wrap(err, "creating HomeKit server")
	}
	server.Pin = c.String("homekit-pin")
	server.Ifaces = c.StringSlice("interface")
	if port := c.Int("homekit-port"); port != 0 {
		server.Addr = fmt.Sprintf(":%d", port)
	}

	go controller.Run(ctx)

	slog.InfoContext(ctx, "Starting HomeKit accessory server",
		"name", controller.accessory.Name(),
		"setup-code", server.Pin[:3]+"-"+server.Pin[3:5]+"-"+server.Pin[5:],
		"paired", server.IsPaired(),
		"data-dir", dataDir,
	)
	if err := server.ListenAndServe(ctx); err != nil && ctx.Err() == nil {
		return errors.Wrap(err, "running HomeKit server")
	}
	slog.Info("HomeKit accessory server stopped")
	return nil
}

// findFireplace returns the fireplace to control. It keeps searching until the
// fireplace answers, because at boot the network or the fireplace may not be
// ready yet. A serial or PIN of 0 matches any fireplace.
func findFireplace(ctx context.Context, ip string, serial uint32, pin uint16) (*firecontrol.Fireplace, error) {
	if ip != "" {
		addr := net.ParseIP(ip)
		if addr == nil {
			return nil, fmt.Errorf("invalid fireplace IP %q", ip)
		}
		fp := firecontrol.NewFireplace(addr)
		fp.Serial = serial
		for {
			err := fp.Refresh()
			if err == nil {
				slog.Info("Fireplace responded", "ip", ip)
				return fp, nil
			}
			slog.Warn("Fireplace did not respond, retrying", "ip", ip, "error", err, "retry-in", searchInterval)
			if err := sleep(ctx, searchInterval); err != nil {
				return nil, err
			}
		}
	}

	for {
		slog.Info("Searching for fireplaces")
		found, err := firecontrol.SearchForFireplaces()
		if err != nil {
			slog.Warn("Fireplace search failed", "error", err)
		}

		var matches []*firecontrol.Fireplace
		for _, fp := range found {
			if (serial == 0 || fp.Serial == serial) && (pin == 0 || fp.PIN == pin) {
				matches = append(matches, fp)
			} else {
				slog.Warn("Skipping fireplace that does not match --serial and --pin",
					"ip", fp.Addr.IP.String(), "serial", fp.Serial, "pin", fp.PIN, "want-serial", serial, "want-pin", pin)
			}
		}

		switch len(matches) {
		case 1:
			slog.Info("Found fireplace", "ip", matches[0].Addr.IP.String(), "serial", matches[0].Serial)
			return matches[0], nil
		case 0:
			slog.Warn("No matching fireplace found, retrying", "found", len(found), "retry-in", searchInterval)
		default:
			for _, fp := range matches {
				slog.Error("Found several fireplaces; choose one with --serial", "ip", fp.Addr.IP.String(), "serial", fp.Serial)
			}
			return nil, errors.New("several fireplaces found; set --serial and --pin")
		}

		if err := sleep(ctx, searchInterval); err != nil {
			return nil, err
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// Run polls the fireplace status and executes instructions from HomeKit one
// at a time until ctx is cancelled.
func (fc *FireplaceController) Run(ctx context.Context) {
	ticker := time.NewTicker(refreshInterval)
	defer ticker.Stop()

	fc.refresh(ctx)
	for {
		select {
		case <-ctx.Done():
			slog.InfoContext(ctx, "Stopping fireplace controller")
			return
		case <-ticker.C:
			fc.refresh(ctx)
		case msg := <-fc.queue:
			slog.DebugContext(ctx, "Received instruction", "instruction", msg.Instruction)
			switch i := msg.Instruction.(type) {
			case SetTemperatureInstruction:
				msg.responseChan <- fc.fireplace.SetTemperature(i.Temperature)
			case SetPowerInstruction:
				if i.Power {
					msg.responseChan <- fc.fireplace.PowerOn()
				} else {
					msg.responseChan <- fc.fireplace.PowerOff()
				}
			}
		}
	}
}

// execute queues an instruction for Run and waits for its result.
func (fc *FireplaceController) execute(ctx context.Context, instruction Instruction) error {
	msg := Envelope{Instruction: instruction, responseChan: make(chan error, 1)}
	select {
	case fc.queue <- msg:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-msg.responseChan:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (fc *FireplaceController) refresh(ctx context.Context) {
	if err := fc.refreshStatus(); err != nil {
		slog.ErrorContext(ctx, "Failed to refresh fireplace", "error", err)
		return
	}
	slog.InfoContext(ctx, "Refreshed fireplace",
		"room-temperature", fc.fireplace.Status.CurrentTemperature,
		"target-temperature", fc.fireplace.Status.TargetTempertaure,
		"status", fireplaceStatusString(fc.fireplace.Status),
	)
}

func (fc *FireplaceController) createAccessory(ctx context.Context) {
	acc := accessory.NewThermostat(accessory.Info{
		Name:         "Fireplace",
		SerialNumber: fmt.Sprintf("FP-%d", fc.fireplace.Serial),
		Manufacturer: "Escea",
		Model:        "Escea Fireplace",
		Firmware:     "1.0.0",
	})

	// Configure display units to be in Celsius
	acc.Thermostat.TemperatureDisplayUnits.SetValue(characteristic.TemperatureDisplayUnitsCelsius)

	acc.Thermostat.TargetTemperature.SetStepValue(1)
	acc.Thermostat.TargetTemperature.SetMaxValue(30)

	acc.Thermostat.TargetTemperature.OnSetRemoteValue(func(v float64) error {
		slog.InfoContext(ctx, "Target Temperature Set", "value", v)

		if err := fc.execute(ctx, SetTemperatureInstruction{Temperature: int(v)}); err != nil {
			slog.ErrorContext(ctx, "Failed to set target temperature", "error", err, "temperature", v)
			return errors.Wrap(err, "setting target temperature")
		}
		slog.InfoContext(ctx, "Successfully set target temperature", "temperature", v)
		return nil
	})

	acc.Thermostat.TargetHeatingCoolingState.ValidVals = []int{characteristic.TargetHeatingCoolingStateHeat, characteristic.TargetHeatingCoolingStateOff}
	acc.Thermostat.TargetHeatingCoolingState.OnSetRemoteValue(func(targetState int) error {
		var power bool
		switch targetState {
		case characteristic.TargetHeatingCoolingStateHeat:
			power = true
		case characteristic.TargetHeatingCoolingStateOff:
			power = false
		default:
			slog.InfoContext(ctx, "Ignoring unsupported TargetHeatingCoolingState", "state", targetState)
			return nil
		}

		slog.InfoContext(ctx, "Setting power state", "on", power)
		if err := fc.execute(ctx, SetPowerInstruction{Power: power}); err != nil {
			slog.ErrorContext(ctx, "Failed to set power state", "error", err, "on", power)
			return errors.Wrap(err, "setting power state")
		}
		slog.InfoContext(ctx, "Successfully set power state", "on", power)
		return nil
	})

	fc.accessory = acc
}

func (fc *FireplaceController) refreshStatus() error {
	err := fc.fireplace.Refresh()
	if err != nil {
		return errors.Wrap(err, "refreshing fireplace")
	}

	th := fc.accessory.Thermostat
	th.CurrentTemperature.SetValue(float64(fc.fireplace.Status.CurrentTemperature))

	if fc.fireplace.Status.IsOn {
		th.TargetTemperature.SetValue(float64(fc.fireplace.Status.TargetTempertaure))
		err = th.TargetHeatingCoolingState.SetValue(characteristic.TargetHeatingCoolingStateHeat)
		if err != nil {
			return errors.Wrap(err, "setting target heating cooling state")
		}
		err = th.CurrentHeatingCoolingState.SetValue(characteristic.CurrentHeatingCoolingStateHeat)
		if err != nil {
			return errors.Wrap(err, "setting current heating cooling state")
		}
	} else {
		err = th.TargetHeatingCoolingState.SetValue(characteristic.TargetHeatingCoolingStateOff)
		if err != nil {
			return errors.Wrap(err, "setting target heating cooling state")
		}
		err = th.CurrentHeatingCoolingState.SetValue(characteristic.CurrentHeatingCoolingStateOff)
		if err != nil {
			return errors.Wrap(err, "setting current heating cooling state")
		}
	}

	return nil
}

func fireplaceStatusString(status *firecontrol.Status) string {
	if status.IsOn {
		return "On"
	}
	return "Off"
}
