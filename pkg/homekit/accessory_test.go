package homekit

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/brutella/hap"
	"github.com/ivanvanderbyl/escea-fireplace/pkg/firecontrol"

	"github.com/stretchr/testify/assert"
)

func TestValidateSetupCode(t *testing.T) {
	a := assert.New(t)

	a.NoError(validateSetupCode("79006627"))

	// An empty FIRECONTROL_HOMEKIT_PIN used to crash the service when the code was logged.
	for _, code := range []string{"", "1234", "1234567", "123456789", "1234567a", "790-06-627", "12345678", "00000000"} {
		a.Error(validateSetupCode(code), code)
	}
}

func TestReadsFailWhileFireplaceIsOffline(t *testing.T) {
	a := assert.New(t)

	fc := &FireplaceController{fireplace: firecontrol.NewFireplace(net.IPv4(192, 0, 2, 1))}
	fc.createAccessory(context.Background())
	temp := fc.accessory.Thermostat.CurrentTemperature
	temp.SetValue(24)

	// Before the first status, HomeKit must not see the placeholder values.
	_, status := temp.ValueRequest(nil)
	a.Equal(hap.JsonStatusServiceCommunicationFailure, status)

	fc.lastRefresh.Store(time.Now().UnixNano())
	v, status := temp.ValueRequest(nil)
	a.Equal(0, status)
	a.Equal(24.0, v)

	// The fireplace stopped answering just over staleAfter ago.
	fc.lastRefresh.Store(time.Now().Add(-staleAfter - time.Second).UnixNano())
	_, status = temp.ValueRequest(nil)
	a.Equal(hap.JsonStatusServiceCommunicationFailure, status)
}

func TestOvertempDecision(t *testing.T) {
	const notHeld = time.Duration(-1)
	status := func(on bool, room, target uint8) *firecontrol.Status {
		return &firecontrol.Status{IsOn: on, CurrentTemperature: room, TargetTempertaure: target}
	}

	tests := []struct {
		name    string
		status  *firecontrol.Status
		enabled bool
		heldFor time.Duration
		runFor  time.Duration
		want    overtempAction
	}{
		{"heat, room at target keeps burning", status(true, 25, 25), true, notHeld, time.Hour, overtempNone},
		{"heat, room above target switches off", status(true, 26, 25), true, notHeld, time.Hour, overtempPowerOff},
		{"auto, room above target keeps burning", status(true, 26, 25), false, notHeld, time.Hour, overtempNone},
		{"off by hand, room cold is never lit", status(false, 18, 25), true, notHeld, notHeld, overtempNone},
		{"held, room at target stays off", status(false, 25, 25), true, 10 * time.Minute, time.Hour, overtempNone},
		{"held, room below target relights", status(false, 24, 25), true, overtempMinOff, time.Hour, overtempPowerOn},
		{"held, room below target too soon", status(false, 24, 25), true, overtempMinOff - time.Second, time.Hour, overtempNone},
		{"heat, just under the run limit", status(true, 24, 25), true, notHeld, maxRunTime - time.Second, overtempNone},
		{"heat, run limit switches off", status(true, 24, 25), true, notHeld, maxRunTime, overtempTimeUp},
		{"auto, run limit switches off", status(true, 26, 25), false, notHeld, maxRunTime, overtempTimeUp},
		{"held at the run limit is not relit", status(false, 20, 25), true, 30 * time.Minute, maxRunTime, overtempTimeUp},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, overtempDecision(tt.status, tt.enabled, tt.heldFor, tt.runFor), tt.name)
	}
}

var errNoAnswer = errors.New("i/o timeout")

// fakeFire is a fireplace that answers from memory and records the power
// commands it is sent.
type fakeFire struct {
	fp           *firecontrol.Fireplace
	on           bool
	room, target uint8
	commands     []string

	down      bool // no request is answered
	failAfter int  // when positive, the failAfter-th request from now is not answered
	ignoreOff bool // POWER_OFF is acknowledged, but the fire keeps burning
	lightFor  int  // after POWER_ON, this many status replies still report the fire off
	lighting  int
}

func (f *fakeFire) answer() error {
	if f.failAfter > 0 {
		f.failAfter--
		if f.failAfter == 0 {
			return errNoAnswer
		}
	}
	if f.down {
		return errNoAnswer
	}
	return nil
}

func (f *fakeFire) Refresh() error {
	if err := f.answer(); err != nil {
		return err
	}
	on := f.on
	if f.lighting > 0 {
		f.lighting--
		on = false
	}
	f.fp.Status = &firecontrol.Status{IsOn: on, CurrentTemperature: f.room, TargetTempertaure: f.target}
	return nil
}

func (f *fakeFire) PowerOn() error {
	if err := f.answer(); err != nil {
		return err
	}
	f.commands = append(f.commands, "on")
	if !f.on {
		f.on, f.lighting = true, f.lightFor
	}
	return nil
}

func (f *fakeFire) PowerOff() error {
	if err := f.answer(); err != nil {
		return err
	}
	f.commands = append(f.commands, "off")
	if !f.ignoreOff {
		f.on = false
	}
	return nil
}

func (f *fakeFire) SetTemperature(newTemp int) error {
	if err := f.answer(); err != nil {
		return err
	}
	f.target = uint8(newTemp)
	return nil
}

// testController is a controller for a fake fire, with a clock the test moves.
type testController struct {
	*FireplaceController
	fire  *fakeFire
	clock time.Time
}

// start returns a controller as it is after the command starts with store as
// its data directory.
func start(store hap.Store, fire *fakeFire, clock time.Time) *testController {
	fire.fp = firecontrol.NewFireplace(net.IPv4(192, 0, 2, 1))
	tc := &testController{fire: fire, clock: clock}
	tc.FireplaceController = newFireplaceController(context.Background(), fire.fp, store, true)
	tc.rpc = fire
	tc.now = func() time.Time { return tc.clock }
	return tc
}

// pollAfter moves the clock forward and polls the fireplace, as Run does.
func (tc *testController) pollAfter(d time.Duration) {
	tc.clock = tc.clock.Add(d)
	tc.refresh(context.Background())
}

var t0 = time.Date(2026, 12, 7, 22, 35, 0, 0, time.UTC)

func TestHeldFireIsNotRelitAfterARequestFails(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name   string
		before func(fire *fakeFire)
		after  func(tc *testController)
	}{
		{name: "status request", after: func(tc *testController) {
			tc.fire.failAfter = 1
			tc.pollAfter(refreshInterval)
		}},
		{name: "status request, then found at a new address", after: func(tc *testController) {
			tc.search = func() ([]*firecontrol.Fireplace, error) {
				moved := firecontrol.NewFireplace(net.IPv4(192, 0, 2, 2))
				return []*firecontrol.Fireplace{moved}, nil
			}
			tc.fire.failAfter = 1
			tc.pollAfter(refreshInterval)
		}},
		{name: "status request after the switch-off", before: func(fire *fakeFire) {
			fire.failAfter = 3 // status, POWER_OFF, status
		}},
		{name: "set temperature", after: func(tc *testController) {
			tc.fire.failAfter = 1
			assert.Error(t, tc.handle(ctx, SetTemperatureInstruction{Temperature: 25}))
		}},
		{name: "relight", after: func(tc *testController) {
			tc.fire.room = 20
			tc.fire.failAfter = 2 // status, POWER_ON
			tc.pollAfter(overtempMinOff)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fire := &fakeFire{on: true, room: 27, target: 26}
			tc := start(hap.NewMemStore(), fire, t0)
			if tt.before != nil {
				tt.before(fire)
			}
			tc.pollAfter(0)
			assert.Equal(t, []string{"off"}, fire.commands, "Overtemp Shut Off switches the fire off")
			if tt.after != nil {
				tt.after(tc)
			}

			// The fire may have lost power in between, so it must stay off.
			fire.room = 20
			tc.pollAfter(overtempMinOff)
			tc.pollAfter(overtempMinOff)
			assert.Equal(t, []string{"off"}, fire.commands)
		})
	}
}

func TestHeatCycleDoesNotExtendTheRunLimit(t *testing.T) {
	// Lit from the remote. After a relight it reports off while it lights.
	fire := &fakeFire{on: true, room: 27, target: 26, lightFor: 2}
	tc := start(hap.NewMemStore(), fire, t0)

	tc.pollAfter(0)
	assert.Equal(t, []string{"off"}, fire.commands, "room above target")

	fire.room = 25
	tc.pollAfter(overtempMinOff - time.Second)
	assert.Equal(t, []string{"off"}, fire.commands, "too soon to relight")
	tc.pollAfter(time.Second)
	assert.Equal(t, []string{"off", "on"}, fire.commands, "room below target")
	tc.pollAfter(refreshInterval) // still lighting
	tc.pollAfter(refreshInterval)
	assert.True(t, fire.fp.Status.IsOn)

	tc.clock = t0.Add(maxRunTime - time.Second)
	tc.pollAfter(0)
	assert.Equal(t, []string{"off", "on"}, fire.commands, "just under the limit")
	tc.pollAfter(time.Second)
	assert.Equal(t, []string{"off", "on", "off"}, fire.commands, "2 hours after it was first seen on")

	fire.room = 20
	tc.pollAfter(overtempMinOff)
	assert.Equal(t, []string{"off", "on", "off"}, fire.commands, "not relit after the limit")
}

func TestRunLimitSwitchesOffUntilTheFireIsOff(t *testing.T) {
	fire := &fakeFire{on: true, room: 20, target: 26, ignoreOff: true}
	tc := start(hap.NewMemStore(), fire, t0)
	tc.pollAfter(0)

	tc.pollAfter(maxRunTime)
	assert.Equal(t, []string{"off"}, fire.commands)
	tc.pollAfter(refreshInterval)
	assert.Equal(t, []string{"off", "off"}, fire.commands, "still on, so POWER_OFF is sent again")

	fire.ignoreOff = false
	tc.pollAfter(refreshInterval)
	tc.pollAfter(refreshInterval)
	assert.Equal(t, []string{"off", "off", "off"}, fire.commands)

	// Lit from the remote again: a new 2 hours.
	fire.on = true
	tc.pollAfter(refreshInterval)
	tc.pollAfter(maxRunTime - time.Second)
	assert.Equal(t, []string{"off", "off", "off"}, fire.commands)
	tc.pollAfter(time.Second)
	assert.Equal(t, []string{"off", "off", "off", "off"}, fire.commands)
}

func TestTurningOnFromHomeKitWhileHeldStartsANewRun(t *testing.T) {
	fire := &fakeFire{on: true, room: 25, target: 26}
	tc := start(hap.NewMemStore(), fire, t0)
	tc.pollAfter(0)

	fire.room = 27
	tc.pollAfter(110 * time.Minute)
	assert.Equal(t, []string{"off"}, fire.commands, "held off at 1 h 50 min")

	tc.clock = tc.clock.Add(5 * time.Minute)
	turnedOn := tc.clock
	assert.NoError(t, tc.handle(context.Background(), SetModeInstruction{Overtemp: true}))
	assert.Equal(t, []string{"off", "on"}, fire.commands)

	fire.room = 25
	tc.pollAfter(10 * time.Minute)
	assert.Equal(t, []string{"off", "on"}, fire.commands, "past 2 hours since it was first lit")

	tc.clock = turnedOn.Add(maxRunTime)
	tc.pollAfter(0)
	assert.Equal(t, []string{"off", "on", "off"}, fire.commands, "2 hours after it was turned on in the Home app")
}

func TestChangingModeWhileLit(t *testing.T) {
	store := hap.NewMemStore()
	assert.NoError(t, store.Set(modeStoreKey, []byte("auto")))
	fire := &fakeFire{on: true, room: 27, target: 26}
	tc := start(store, fire, t0)
	tc.pollAfter(0)
	assert.Empty(t, fire.commands, "Auto keeps burning above the target")

	tc.clock = tc.clock.Add(time.Hour)
	assert.NoError(t, tc.handle(context.Background(), SetModeInstruction{Overtemp: true}))
	assert.Empty(t, fire.commands, "a lit fire is not sent POWER_ON")
	mode, _ := store.Get(modeStoreKey)
	assert.Equal(t, "heat", string(mode))

	tc.pollAfter(refreshInterval)
	assert.Equal(t, []string{"off"}, fire.commands, "Heat switches off above the target")

	// The mode change did not restart the 2 hours: the hold ends at the limit.
	fire.room = 20
	tc.clock = t0.Add(maxRunTime)
	tc.pollAfter(0)
	tc.pollAfter(overtempMinOff)
	assert.Equal(t, []string{"off"}, fire.commands)
}

func TestModeIsKeptWhenTheFireDoesNotAnswer(t *testing.T) {
	store := hap.NewMemStore()
	fire := &fakeFire{room: 20, target: 26}
	tc := start(store, fire, t0)
	tc.pollAfter(0)

	fire.down = true
	assert.Error(t, tc.handle(context.Background(), SetModeInstruction{Overtemp: false}))
	assert.True(t, tc.overtemp.Load(), "still Heat")
	_, err := store.Get(modeStoreKey)
	assert.Error(t, err, "no mode saved")
}

func TestRestartKeepsTheRunLimit(t *testing.T) {
	store := hap.NewMemStore()
	fire := &fakeFire{on: true, room: 20, target: 26}
	start(store, fire, t0).pollAfter(0)

	tc := start(store, fire, t0.Add(time.Hour))
	tc.pollAfter(0)
	tc.pollAfter(time.Hour - time.Second)
	assert.Empty(t, fire.commands)
	tc.pollAfter(time.Second)
	assert.Equal(t, []string{"off"}, fire.commands, "2 hours after it was first seen on, across the restart")

	// The run ended, so a restart does not count from it when the fire is lit again.
	tc.pollAfter(refreshInterval)
	fire.on = true
	tc = start(store, fire, tc.clock.Add(3*time.Hour))
	tc.pollAfter(0)
	assert.Equal(t, []string{"off"}, fire.commands)
}

func TestRestartDoesNotRelightAHeldFire(t *testing.T) {
	store := hap.NewMemStore()
	fire := &fakeFire{on: true, room: 27, target: 26}
	start(store, fire, t0).pollAfter(0)
	assert.Equal(t, []string{"off"}, fire.commands)

	fire.room = 20
	tc := start(store, fire, t0.Add(overtempMinOff))
	tc.pollAfter(0)
	tc.pollAfter(overtempMinOff)
	assert.Equal(t, []string{"off"}, fire.commands)
}
