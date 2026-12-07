package homekit

import (
	"context"
	"fmt"
	syslog "log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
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
	// fireplaceRPC is the requests the controller sends to the fireplace.
	// Refresh updates the Status of the controller's fireplace. Tests fake it.
	fireplaceRPC interface {
		Refresh() error
		PowerOn() error
		PowerOff() error
		SetTemperature(newTemp int) error
	}

	FireplaceController struct {
		fireplace *firecontrol.Fireplace
		rpc       fireplaceRPC
		accessory *accessory.Thermostat
		queue     chan Envelope
		now       func() time.Time

		// search finds the fireplaces on the network. The controller searches
		// when the fireplace stops answering, in case it came back from a power
		// cut with a new IP address. Nil with --ip, which skips searching.
		search func() ([]*firecontrol.Fireplace, error)
		// lastRefresh is when the fireplace last answered; nil before it has.
		// HTTP handlers read it, so it is atomic. It keeps the monotonic clock
		// reading, so a change of the wall clock does not affect isOnline.
		lastRefresh atomic.Pointer[time.Time]
		// offline is only used by Run, to log when the fireplace stops and starts answering.
		offline bool

		// overtemp is true in Heat mode, which heats to the target with
		// Overtemp Shut Off, and false in Auto mode, which runs continuously.
		// Run writes it and the startup log reads it, so it is atomic.
		overtemp atomic.Bool
		// store persists the mode and runningSince across restarts.
		store hap.Store
		// heldSince is when Overtemp Shut Off last switched the fire off; zero
		// when it is not holding the fire off. Only used by Run, and never
		// persisted, so a restart never relights the fire. Any request the
		// fireplace does not answer ends the hold, because the fire may have
		// lost power.
		heldSince time.Time
		// heldSeenOff is whether a status has shown the fire off during the
		// current hold. A fire then seen on was lit by a person; without it, the
		// fire may only have ignored POWER_OFF.
		heldSeenOff bool
		// runningSince is when the current run started: when the fire was turned
		// on in the Home app or first seen on. The run includes the time
		// Overtemp Shut Off holds the fire off, and ends when the fire is seen
		// off and not held. Zero between runs. Only used by Run. Change it with
		// setRunningSince, which persists it so a restart keeps the run limit.
		runningSince time.Time
		// runSeen is when this process first knew of the current run. It differs
		// from runningSince only for a run loaded from the store; see runFor.
		runSeen time.Time
		// litAt is when POWER_ON was last sent; zero once the fire is seen on.
		// The fire can report off while it lights, which does not end the run.
		litAt time.Time
	}

	Instruction interface {
		isInstruction()
	}

	SetTemperatureInstruction struct {
		Temperature int
	}

	// PowerOffInstruction turns the fire off.
	PowerOffInstruction struct{}

	// SetModeInstruction turns the fire on in Heat mode, with Overtemp Shut
	// Off, or in Auto mode.
	SetModeInstruction struct {
		Overtemp bool
	}

	Envelope struct {
		Instruction  Instruction
		responseChan chan error
	}
)

func (i SetTemperatureInstruction) isInstruction() {}
func (i PowerOffInstruction) isInstruction()       {}
func (i SetModeInstruction) isInstruction()        {}

const (
	refreshInterval = 30 * time.Second
	searchInterval  = 10 * time.Second
	// staleAfter is how long the last status stays valid. After two missed
	// refreshes, HomeKit reads fail and the Home app shows No Response
	// instead of the last known state.
	staleAfter = 2*refreshInterval + 15*time.Second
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
			Usage:    "PIN of the fireplace to control, found on the inside of the remote control. Checked during the search, so not used with --ip",
			Category: "Escea Fireplace Settings",
		},
		&cli.StringFlag{
			Name:     "ip",
			Usage:    "IP address of the fireplace. Skips the broadcast search; needs --serial",
			Category: "Escea Fireplace Settings",
		},
		&cli.BoolFlag{
			Name:     "overtemp",
			Usage:    "Start in Heat mode, with Overtemp Shut Off: the fire switches off when the room rises above the target and relights once the room cools below it (after at least 5 minutes). --overtemp=false starts in Auto mode, which runs continuously. In both modes the fire is switched off for good 2 hours after it was turned on. Choosing a mode in the Home app overrides this",
			Value:    true,
			EnvVars:  []string{"FIRECONTROL_OVERTEMP"},
			Category: "Escea Fireplace Settings",
		},
		&cli.StringFlag{
			Name:     "homekit-pin",
			Usage:    "8-digit setup code to enter in the Home app when adding the accessory",
			Value:    defaultSetupCode,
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

	setupCode := c.String("homekit-pin")
	if err := validateSetupCode(setupCode); err != nil {
		return err
	}
	if setupCode == defaultSetupCode {
		slog.Warn("Using the default HomeKit setup code, which anyone on the network can use to pair first; set --homekit-pin", "setup-code", defaultSetupCode)
	}

	if c.String("ip") != "" && c.Int("serial") == 0 {
		return errors.New("--ip needs --serial; run `firecontrol search` to find it")
	}
	if c.String("ip") != "" && c.Int("pin") != 0 {
		slog.Warn("Ignoring --pin, because the fireplace's PIN is only reported by the search that --ip skips")
	}

	dataDir := c.String("data-dir")
	if dataDir == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			return errors.Wrap(err, "finding a data directory; set --data-dir")
		}
		dataDir = filepath.Join(configDir, "firecontrol")
	}
	// Resolve now, so the pairings stay in one place whatever the working directory is.
	dataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return errors.Wrap(err, "resolving data directory")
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

	// hap.NewFsStore panics when it cannot create the directory, so create it here.
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return errors.Wrap(err, "creating data directory")
	}

	ctx = slogctx.Append(ctx, "serial", fireplace.Serial) // not the IP, which can change after a power cut
	controller := newFireplaceController(ctx, fireplace, hap.NewFsStore(dataDir), c.Bool("overtemp"))
	if c.String("ip") == "" {
		controller.search = firecontrol.SearchForFireplaces
	}
	server, err := hap.NewServer(controller.store, controller.accessory.A)
	if err != nil {
		return errors.Wrap(err, "creating HomeKit server")
	}
	server.Pin = setupCode
	server.Ifaces = c.StringSlice("interface")
	if port := c.Int("homekit-port"); port != 0 {
		server.Addr = fmt.Sprintf(":%d", port)
	}

	go controller.Run(ctx)

	slog.InfoContext(ctx, "Starting HomeKit accessory server",
		"name", controller.accessory.Name(),
		"setup-code", setupCode[:3]+"-"+setupCode[3:5]+"-"+setupCode[5:],
		"paired", server.IsPaired(),
		"mode", modeName(controller.overtemp.Load()),
		"data-dir", dataDir,
	)
	if err := server.ListenAndServe(ctx); err != nil && ctx.Err() == nil {
		return errors.Wrap(err, "running HomeKit server")
	}
	slog.Info("HomeKit accessory server stopped")
	return nil
}

// newFireplaceController returns a controller for fireplace that keeps its
// state in store. overtemp is the mode before one is chosen in the Home app.
func newFireplaceController(ctx context.Context, fireplace *firecontrol.Fireplace, store hap.Store, overtemp bool) *FireplaceController {
	fc := &FireplaceController{
		fireplace: fireplace,
		rpc:       fireplace,
		queue:     make(chan Envelope),
		now:       time.Now,
		store:     store,
	}
	if b, err := store.Get(modeStoreKey); err == nil {
		overtemp = string(b) != "auto"
	}
	fc.overtemp.Store(overtemp)
	if b, err := store.Get(runningSinceStoreKey); err == nil {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
		if err != nil {
			slog.ErrorContext(ctx, "Ignoring the saved start of the run, which is unreadable; a lit fire gets a new run limit", "error", err)
		} else {
			fc.runningSince = t
		}
	}
	fc.createAccessory(ctx)
	return fc
}

// defaultSetupCode is brutella/hap's default HomeKit setup code.
const defaultSetupCode = "00102003"

// validateSetupCode reports whether code can be used to pair in the Home app:
// 8 digits, and not one of the codes HomeKit rejects as insecure.
func validateSetupCode(code string) error {
	if len(code) != 8 || strings.Trim(code, "0123456789") != "" {
		return fmt.Errorf("HomeKit setup code must be exactly 8 digits, such as 79006627, got %q", code)
	}
	if hap.InvalidPins[code] {
		return fmt.Errorf("HomeKit setup code %s is too easy to guess; choose another", code)
	}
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
			msg.responseChan <- fc.handle(ctx, msg.Instruction)
		}
	}
}

// handle executes one instruction from HomeKit.
func (fc *FireplaceController) handle(ctx context.Context, instruction Instruction) error {
	switch i := instruction.(type) {
	case SetTemperatureInstruction:
		err := fc.rpc.SetTemperature(i.Temperature)
		if err != nil && !errors.Is(err, firecontrol.ErrInvalidTemperature) {
			fc.release(ctx, "fireplace not answering")
		}
		return err
	case SetModeInstruction:
		return fc.turnOn(ctx, i.Overtemp)
	case PowerOffInstruction:
		// A person chose off, so Overtemp Shut Off stops holding the fire off,
		// whether or not the fire answers.
		fc.release(ctx, "turned off from HomeKit")
		fc.litAt = time.Time{}
		return fc.rpc.PowerOff()
	}
	return fmt.Errorf("unknown instruction %T", instruction)
}

// turnOn handles Heat or Auto being chosen in the Home app. It lights the fire
// unless it is already burning, and then changes the mode, so the mode stays
// as it was when the fire does not answer.
func (fc *FireplaceController) turnOn(ctx context.Context, overtemp bool) error {
	// The last status is up to refreshInterval old, and the fire may have been
	// switched from its remote since.
	if err := fc.refreshStatus(); err != nil {
		fc.release(ctx, "fireplace not answering")
		return err
	}
	now := fc.now()
	fc.noteStatus(ctx, now)
	if !fc.fireplace.Status.IsOn {
		if err := fc.rpc.PowerOn(); err != nil {
			fc.release(ctx, "fireplace not answering")
			return err
		}
		// A person lit it, so it runs for the full time from now. A fire that
		// is already burning keeps its run limit: changing the mode never
		// extends it.
		fc.heldSince = time.Time{}
		fc.litAt = now
		fc.setRunningSince(ctx, now)
	}

	if fc.overtemp.Swap(overtemp) != overtemp {
		slog.InfoContext(ctx, "Mode set", "mode", modeName(overtemp))
	}
	if err := fc.store.Set(modeStoreKey, []byte(modeName(overtemp))); err != nil {
		slog.WarnContext(ctx, "Failed to save mode", "error", err)
	}
	return nil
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
	err := fc.refreshStatus()
	if err != nil {
		// The fire may have lost power or been turned off by hand; never
		// relight it later, even if it answers again in a moment from a new
		// address.
		fc.release(ctx, "fireplace not answering")
		if fc.search != nil && fc.findNewAddress(ctx) {
			err = fc.refreshStatus()
		}
	}
	if err != nil {
		if !fc.offline {
			fc.offline = true
			slog.WarnContext(ctx, "Fireplace stopped answering; HomeKit shows No Response once its last status is stale",
				"ip", fc.fireplace.Addr.IP.String(), "error", err.Error(), "stale-after", staleAfter)
		} else {
			slog.DebugContext(ctx, "Fireplace still not answering", "error", err)
		}
		return
	}
	if fc.offline {
		fc.offline = false
		slog.InfoContext(ctx, "Fireplace is answering again")
	}
	slog.InfoContext(ctx, "Refreshed fireplace",
		"ip", fc.fireplace.Addr.IP.String(),
		"room-temperature", fc.fireplace.Status.CurrentTemperature,
		"target-temperature", fc.fireplace.Status.TargetTempertaure,
		"status", fireplaceStatusString(fc.fireplace.Status),
	)
	fc.checkOvertemp(ctx)
}

// findNewAddress searches for the fireplace by serial number and reports
// whether it now has a different address, such as after a power cut.
func (fc *FireplaceController) findNewAddress(ctx context.Context) bool {
	found, err := fc.search()
	if err != nil {
		slog.DebugContext(ctx, "Fireplace search failed", "error", err)
		return false
	}
	for _, fp := range found {
		if fp.Serial == fc.fireplace.Serial && !fp.Addr.IP.Equal(fc.fireplace.Addr.IP) {
			slog.InfoContext(ctx, "Fireplace address changed", "old-ip", fc.fireplace.Addr.IP.String(), "new-ip", fp.Addr.IP.String())
			fc.fireplace.Addr = fp.Addr
			return true
		}
	}
	return false
}

const (
	// overtempMinOff is the shortest time the fire stays off before it is
	// relit, so it does not cycle its ignition.
	overtempMinOff = 5 * time.Minute
	// maxRunTime is how long the fire runs at most in Heat or Auto mode,
	// counted from when it was turned on. Then it is switched off and stays off.
	maxRunTime = 2 * time.Hour
	// overtempMinRun is the least time left of the run for which the fire is
	// still relit, so it is not lit only to be switched off at the run limit.
	overtempMinRun = 10 * time.Minute
	// lightingGrace is how long after POWER_ON the fire may still report off
	// without that ending the run. Escea fires take about a minute to light.
	lightingGrace = 2 * time.Minute
)

// Keys in the HomeKit data directory.
const (
	modeStoreKey         = "mode"          // "heat" or "auto"
	runningSinceStoreKey = "running-since" // RFC 3339 time; absent between runs
)

func modeName(overtemp bool) string {
	if overtemp {
		return "heat"
	}
	return "auto"
}

type overtempAction int

const (
	overtempNone     overtempAction = iota
	overtempPowerOff                // the room is above the target: switch the fire off and hold it off
	overtempPowerOn                 // the room is below the target again: relight the fire
	overtempTimeUp                  // maxRunTime reached: switch the fire off if it is on, and leave it off
)

// overtempDecision works like Escea's own Overtemp Shut Off Mode: the fire
// goes off when the room exceeds the target and relights when the room falls
// below it. The LAN protocol cannot leave just the pilot lit, so the fire is
// switched off entirely. heldFor is how long it has been held off, or a
// negative duration when it is not held.
//
// runFor is how long the current run has lasted, or negative between runs.
func overtempDecision(s *firecontrol.Status, enabled bool, heldFor, runFor time.Duration) overtempAction {
	held := heldFor >= 0
	switch {
	case runFor >= maxRunTime && (s.IsOn || held):
		return overtempTimeUp
	case !enabled:
		// Auto: the fire is left to itself until the run limit.
	case s.IsOn:
		if s.CurrentTemperature > s.TargetTempertaure {
			return overtempPowerOff
		}
	case !held:
		// Off, and not by us: never light it.
	case s.CurrentTemperature < s.TargetTempertaure && heldFor >= overtempMinOff && runFor+overtempMinRun <= maxRunTime:
		return overtempPowerOn
	}
	return overtempNone
}

// noteStatus updates the hold and the run from a status the fireplace just
// reported.
func (fc *FireplaceController) noteStatus(ctx context.Context, now time.Time) {
	s := fc.fireplace.Status
	held := !fc.heldSince.IsZero()
	switch {
	case s.IsOn && held && fc.heldSeenOff:
		// A person lit it from the remote during the hold; a relight by us ends
		// the hold first. It runs for the full time from now, as when it is
		// turned on in the Home app.
		fc.setRunningSince(ctx, now)
	case !s.IsOn && held:
		fc.heldSeenOff = true
	}
	if s.IsOn {
		fc.heldSince, fc.litAt = time.Time{}, time.Time{} // turned on again, by us or by hand
		held = false
	}
	switch {
	case !s.IsOn && !held && !fc.lighting(now) && !fc.runningSince.IsZero():
		fc.setRunningSince(ctx, time.Time{}) // turned off, so the next run starts a new limit
	case s.IsOn && fc.runningSince.IsZero():
		fc.setRunningSince(ctx, now)
	}
}

// lighting reports whether POWER_ON was sent so recently that the fire may
// still report off.
func (fc *FireplaceController) lighting(now time.Time) bool {
	return !fc.litAt.IsZero() && now.Sub(fc.litAt) < lightingGrace
}

// runFor reports how long the current run has lasted, or a negative duration
// between runs.
//
// A start loaded from the store is a wall-clock time. If the clock was behind
// when this process started, that start is in the future until the clock is
// corrected. Until then the run counts from when this process first saw it,
// so the fire still runs for at most maxRunTime after a restart.
func (fc *FireplaceController) runFor(ctx context.Context, now time.Time) time.Duration {
	if fc.runningSince.IsZero() {
		return -1
	}
	if fc.runSeen.IsZero() {
		fc.runSeen = now
		if fc.runningSince.After(now) {
			slog.WarnContext(ctx, "The saved start of the run is in the future, so the clock is probably behind; counting the run limit from now until the clock is corrected",
				"saved-start", fc.runningSince)
		}
	}
	return max(now.Sub(fc.runningSince), now.Sub(fc.runSeen))
}

// checkOvertemp applies Overtemp Shut Off and the run limit after each status
// refresh.
func (fc *FireplaceController) checkOvertemp(ctx context.Context) {
	s := fc.fireplace.Status
	now := fc.now()
	fc.noteStatus(ctx, now)
	heldFor := time.Duration(-1)
	if !fc.heldSince.IsZero() {
		heldFor = now.Sub(fc.heldSince)
	}
	log := []any{"room-temperature", s.CurrentTemperature, "target-temperature", s.TargetTempertaure}

	action := overtempDecision(s, fc.overtemp.Load(), heldFor, fc.runFor(ctx, now))
	switch action {
	case overtempTimeUp:
		slog.InfoContext(ctx, "Fire has run for the maximum time; switching it off", append(log, "max-run-time", maxRunTime)...)
		if s.IsOn {
			if err := fc.rpc.PowerOff(); err != nil {
				slog.ErrorContext(ctx, "Failed to switch the fire off at the maximum run time", "error", err)
				return
			}
		}
		fc.heldSince = time.Time{}
	case overtempPowerOff:
		slog.InfoContext(ctx, "Overtemp Shut Off: room is above target; switching the fire off until it cools", log...)
		if err := fc.rpc.PowerOff(); err != nil {
			slog.ErrorContext(ctx, "Overtemp Shut Off: failed to switch the fire off", "error", err)
			return
		}
		fc.heldSince, fc.heldSeenOff = now, false
	case overtempPowerOn:
		slog.InfoContext(ctx, "Overtemp Shut Off: room is below target; relighting the fire", log...)
		if err := fc.rpc.PowerOn(); err != nil {
			slog.ErrorContext(ctx, "Overtemp Shut Off: failed to relight the fire", "error", err)
			fc.release(ctx, "fireplace not answering")
			return
		}
		fc.heldSince = time.Time{}
		fc.litAt = now
	default:
		return
	}
	if err := fc.refreshStatus(); err != nil {
		slog.WarnContext(ctx, "Failed to refresh after switching the fire", "error", err)
		fc.release(ctx, "fireplace not answering")
		return
	}
	off := !fc.fireplace.Status.IsOn
	switch {
	case action == overtempTimeUp && off:
		// The run is over, so a fire lit from its remote from now on starts a
		// new one. While the fire still reports on, the run goes on and
		// POWER_OFF is sent again at the next poll.
		fc.setRunningSince(ctx, time.Time{})
	case action == overtempPowerOff && off:
		fc.heldSeenOff = true
	}
}

// setRunningSince starts a run at t, or ends the run when t is zero.
func (fc *FireplaceController) setRunningSince(ctx context.Context, t time.Time) {
	fc.runningSince, fc.runSeen = t, t
	if t.IsZero() {
		if err := fc.store.Delete(runningSinceStoreKey); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.ErrorContext(ctx, "Failed to delete the saved start of the run; after a restart, a lit fire may be switched off early", "error", err)
		}
		return
	}
	if err := fc.store.Set(runningSinceStoreKey, []byte(t.UTC().Format(time.RFC3339))); err != nil {
		slog.ErrorContext(ctx, "Failed to save the start of the run; after a restart, the run limit would count from the restart", "error", err)
	}
}

// release stops Overtemp Shut Off holding the fire off; the fire stays off.
func (fc *FireplaceController) release(ctx context.Context, reason string) {
	if fc.heldSince.IsZero() {
		return
	}
	fc.heldSince = time.Time{}
	slog.InfoContext(ctx, "Overtemp Shut Off: leaving the fire off", "reason", reason)
	// The tile showed Heat while the fire was held off; show it as off.
	if err := fc.updateAccessory(); err != nil {
		slog.DebugContext(ctx, "Failed to update HomeKit after releasing Overtemp Shut Off", "error", err)
	}
}

// isOnline reports whether the fireplace answered recently enough for its
// last known state to be shown in HomeKit.
func (fc *FireplaceController) isOnline() bool {
	last := fc.lastRefresh.Load()
	return last != nil && time.Since(*last) < staleAfter
}

// failWhenStale makes HomeKit reads of c fail while the fireplace is offline,
// so the Home app shows No Response rather than a stale state.
func (fc *FireplaceController) failWhenStale(c *characteristic.C) {
	c.ValueRequestFunc = func(*http.Request) (interface{}, int) {
		if !fc.isOnline() {
			return nil, hap.JsonStatusServiceCommunicationFailure
		}
		return c.Value(), 0
	}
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

	fc.failWhenStale(acc.Thermostat.CurrentTemperature.C)
	fc.failWhenStale(acc.Thermostat.TargetTemperature.C)
	fc.failWhenStale(acc.Thermostat.CurrentHeatingCoolingState.C)
	fc.failWhenStale(acc.Thermostat.TargetHeatingCoolingState.C)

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

	// Heat heats to the target with Overtemp Shut Off; Auto runs continuously
	// at the target, as the fire does by itself. The Home app only shows its
	// own mode names, so these are the closest to "heat to temp" and "on".
	acc.Thermostat.TargetHeatingCoolingState.ValidVals = []int{
		characteristic.TargetHeatingCoolingStateOff,
		characteristic.TargetHeatingCoolingStateHeat,
		characteristic.TargetHeatingCoolingStateAuto,
	}
	acc.Thermostat.TargetHeatingCoolingState.OnSetRemoteValue(func(targetState int) error {
		var instruction Instruction
		var state string
		switch targetState {
		case characteristic.TargetHeatingCoolingStateHeat:
			instruction, state = SetModeInstruction{Overtemp: true}, "heat"
		case characteristic.TargetHeatingCoolingStateAuto:
			instruction, state = SetModeInstruction{Overtemp: false}, "auto"
		case characteristic.TargetHeatingCoolingStateOff:
			instruction, state = PowerOffInstruction{}, "off"
		default:
			slog.InfoContext(ctx, "Ignoring unsupported TargetHeatingCoolingState", "state", targetState)
			return nil
		}

		slog.InfoContext(ctx, "Setting power state", "state", state)
		if err := fc.execute(ctx, instruction); err != nil {
			slog.ErrorContext(ctx, "Failed to set power state", "error", err, "state", state)
			return errors.Wrap(err, "setting power state")
		}
		slog.InfoContext(ctx, "Successfully set power state", "state", state)
		return nil
	})

	fc.accessory = acc
}

// refreshStatus asks the fireplace for its status and shows it in HomeKit.
func (fc *FireplaceController) refreshStatus() error {
	if err := fc.rpc.Refresh(); err != nil {
		return errors.Wrap(err, "refreshing fireplace")
	}
	if err := fc.updateAccessory(); err != nil {
		return err
	}
	now := time.Now()
	fc.lastRefresh.Store(&now)
	return nil
}

// updateAccessory shows the last status of the fireplace in HomeKit.
func (fc *FireplaceController) updateAccessory() error {
	var err error
	th := fc.accessory.Thermostat
	th.CurrentTemperature.SetValue(float64(fc.fireplace.Status.CurrentTemperature))

	if fc.fireplace.Status.IsOn || !fc.heldSince.IsZero() || fc.lighting(fc.now()) {
		// While Overtemp Shut Off holds the fire off, and while the fire may
		// still be lighting, HomeKit shows the mode but idle, so turning it off
		// there reaches the fire and cancels the relight.
		th.TargetTemperature.SetValue(float64(fc.fireplace.Status.TargetTempertaure))
		mode := characteristic.TargetHeatingCoolingStateAuto
		if fc.overtemp.Load() {
			mode = characteristic.TargetHeatingCoolingStateHeat
		}
		err = th.TargetHeatingCoolingState.SetValue(mode)
		if err != nil {
			return errors.Wrap(err, "setting target heating cooling state")
		}
		current := characteristic.CurrentHeatingCoolingStateHeat
		if !fc.fireplace.Status.IsOn {
			current = characteristic.CurrentHeatingCoolingStateOff
		}
		err = th.CurrentHeatingCoolingState.SetValue(current)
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
