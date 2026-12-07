package homekit

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/brutella/hap"
	"github.com/brutella/hap/characteristic"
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

	answered := time.Now()
	fc.lastRefresh.Store(&answered)
	v, status := temp.ValueRequest(nil)
	a.Equal(0, status)
	a.Equal(24.0, v)

	// The fireplace stopped answering just over staleAfter ago.
	answered = time.Now().Add(-staleAfter - time.Second)
	fc.lastRefresh.Store(&answered)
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
		{"held, room below target relights with just enough of the run left", status(false, 24, 25), true, overtempMinOff, maxRunTime - overtempMinRun, overtempPowerOn},
		{"held, room below target is not relit near the run limit", status(false, 24, 25), true, overtempMinOff, maxRunTime - overtempMinRun + time.Second, overtempNone},
		{"auto, just under the run limit", status(true, 26, 25), false, notHeld, maxRunTime - time.Second, overtempNone},
		{"auto, run limit switches off", status(true, 26, 25), false, notHeld, maxRunTime, overtempTimeUp},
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

// A fire held off by Overtemp Shut Off is only relit while nothing suggests
// that a person turned it off or that it lost power.
func TestHeldFireIsNotRelit(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name   string
		before func(fire *fakeFire)
		after  func(t *testing.T, tc *testController)
	}{
		{name: "status request fails", after: func(t *testing.T, tc *testController) {
			tc.fire.failAfter = 1
			tc.pollAfter(refreshInterval)
		}},
		{name: "status request fails, then found at a new address", after: func(t *testing.T, tc *testController) {
			tc.search = func() ([]*firecontrol.Fireplace, error) {
				moved := firecontrol.NewFireplace(net.IPv4(192, 0, 2, 2))
				return []*firecontrol.Fireplace{moved}, nil
			}
			tc.fire.failAfter = 1
			tc.pollAfter(refreshInterval)
		}},
		{name: "status request after the switch-off fails", before: func(fire *fakeFire) {
			fire.failAfter = 3 // status, POWER_OFF, status
		}},
		{name: "set temperature fails", after: func(t *testing.T, tc *testController) {
			tc.fire.failAfter = 1
			assert.Error(t, tc.handle(ctx, SetTemperatureInstruction{Temperature: 25}))
		}},
		{name: "relight fails", after: func(t *testing.T, tc *testController) {
			tc.fire.room = 20
			tc.fire.failAfter = 2 // status, POWER_ON
			tc.pollAfter(overtempMinOff)
		}},
		{name: "Auto chosen in the Home app, status request fails", after: func(t *testing.T, tc *testController) {
			tc.fire.failAfter = 1
			assert.Error(t, tc.handle(ctx, SetModeInstruction{Overtemp: false}))
		}},
		{name: "Auto chosen in the Home app, POWER_ON fails", after: func(t *testing.T, tc *testController) {
			tc.fire.failAfter = 2 // status, POWER_ON
			assert.Error(t, tc.handle(ctx, SetModeInstruction{Overtemp: false}))
		}},
		{name: "turned off in the Home app", after: func(t *testing.T, tc *testController) {
			assert.NoError(t, tc.handle(ctx, PowerOffInstruction{}))
		}},
		{name: "turned off in the Home app, and the fire does not answer", after: func(t *testing.T, tc *testController) {
			tc.fire.failAfter = 1
			assert.Error(t, tc.handle(ctx, PowerOffInstruction{}))
		}},
		{name: "lit and turned off again from the remote", after: func(t *testing.T, tc *testController) {
			tc.fire.room, tc.fire.on = 26, true
			tc.pollAfter(refreshInterval)
			tc.fire.on = false
			tc.pollAfter(refreshInterval)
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
				tt.after(t, tc)
			}

			fire.room = 20
			tc.pollAfter(overtempMinOff)
			tc.pollAfter(overtempMinOff)
			assert.NotContains(t, fire.commands, "on")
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
	ctx := context.Background()
	fire := &fakeFire{on: true, room: 20, target: 26, ignoreOff: true}
	tc := start(hap.NewMemStore(), fire, t0)
	tc.pollAfter(0)

	tc.pollAfter(maxRunTime)
	assert.Equal(t, []string{"off"}, fire.commands)
	tc.pollAfter(refreshInterval)
	assert.Equal(t, []string{"off", "off"}, fire.commands, "still on, so POWER_OFF is sent again")

	// Changing the mode of the lit fire does not buy it more time.
	assert.NoError(t, tc.handle(ctx, SetModeInstruction{Overtemp: false}))
	tc.pollAfter(refreshInterval)
	assert.Equal(t, []string{"off", "off", "off"}, fire.commands)

	fire.ignoreOff = false
	tc.pollAfter(refreshInterval)
	assert.Equal(t, []string{"off", "off", "off", "off"}, fire.commands)

	// Lit from the remote seconds later: a new 2 hours, not a switch-off at the next poll.
	fire.on = true
	tc.pollAfter(10 * time.Second)
	tc.pollAfter(maxRunTime - time.Second)
	assert.Equal(t, []string{"off", "off", "off", "off"}, fire.commands)
	tc.pollAfter(time.Second)
	assert.Equal(t, []string{"off", "off", "off", "off", "off"}, fire.commands)
}

// A fire that is still on after Overtemp Shut Off switched it off was not lit
// by a person, so it does not get a new 2 hours.
func TestFireThatIgnoresOvertempShutOffKeepsItsRunLimit(t *testing.T) {
	fire := &fakeFire{on: true, room: 27, target: 26, ignoreOff: true}
	tc := start(hap.NewMemStore(), fire, t0)
	tc.pollAfter(0)
	tc.pollAfter(refreshInterval)
	assert.Equal(t, []string{"off", "off"}, fire.commands)

	fire.room = 20
	tc.clock = t0.Add(maxRunTime - time.Second)
	tc.pollAfter(0)
	assert.Equal(t, []string{"off", "off"}, fire.commands)
	tc.pollAfter(time.Second)
	assert.Equal(t, []string{"off", "off", "off"}, fire.commands, "2 hours after it was first seen on")
}

func TestTurningOnWhileHeldStartsANewRun(t *testing.T) {
	tests := []struct {
		name   string
		turnOn func(t *testing.T, tc *testController)
	}{
		// The tile shows Heat during a hold, and HomeKit does not deliver a
		// write of the value it already shows, so only Auto can be chosen.
		{"Auto chosen in the Home app", func(t *testing.T, tc *testController) {
			tc.clock = tc.clock.Add(5 * time.Minute)
			assert.NoError(t, tc.handle(context.Background(), SetModeInstruction{Overtemp: false}))
			assert.Equal(t, []string{"off", "on"}, tc.fire.commands)
		}},
		{"lit from the remote", func(t *testing.T, tc *testController) {
			tc.fire.on = true
			tc.pollAfter(5 * time.Minute)
			assert.Equal(t, []string{"off"}, tc.fire.commands)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fire := &fakeFire{on: true, room: 25, target: 26}
			tc := start(hap.NewMemStore(), fire, t0)
			tc.pollAfter(0)

			fire.room = 27
			tc.pollAfter(110 * time.Minute)
			assert.Equal(t, []string{"off"}, fire.commands, "held off at 1 h 50 min")

			fire.room = 25
			tt.turnOn(t, tc)
			turnedOn, sent := tc.clock, len(fire.commands)

			tc.pollAfter(10 * time.Minute)
			assert.Len(t, fire.commands, sent, "past 2 hours since it was first lit")
			tc.clock = turnedOn.Add(maxRunTime - time.Second)
			tc.pollAfter(0)
			assert.Len(t, fire.commands, sent)
			tc.pollAfter(time.Second)
			assert.Equal(t, "off", fire.commands[len(fire.commands)-1], "2 hours after it was turned on")
			assert.Len(t, fire.commands, sent+1)
		})
	}
}

// The status from the last poll is up to 30 seconds old when a mode is chosen.
func TestChoosingAModeUsesTheFiresCurrentState(t *testing.T) {
	ctx := context.Background()

	fire := &fakeFire{room: 20, target: 26}
	tc := start(hap.NewMemStore(), fire, t0)
	tc.pollAfter(0)
	fire.on = true // lit from the remote since the poll
	assert.NoError(t, tc.handle(ctx, SetModeInstruction{Overtemp: true}))
	assert.Empty(t, fire.commands, "a lit fire is not sent POWER_ON")

	fire = &fakeFire{on: true, room: 20, target: 26}
	tc = start(hap.NewMemStore(), fire, t0)
	tc.pollAfter(0)
	fire.on = false // turned off from the remote since the poll
	assert.NoError(t, tc.handle(ctx, SetModeInstruction{Overtemp: false}))
	assert.Equal(t, []string{"on"}, fire.commands)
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
	for request, failAfter := range map[string]int{"status": 1, "POWER_ON": 2} {
		store := hap.NewMemStore()
		fire := &fakeFire{room: 20, target: 26}
		tc := start(store, fire, t0)
		tc.pollAfter(0)

		fire.failAfter = failAfter
		assert.Error(t, tc.handle(context.Background(), SetModeInstruction{Overtemp: false}), request)
		assert.True(t, tc.overtemp.Load(), "still Heat after an unanswered %s", request)
		_, err := store.Get(modeStoreKey)
		assert.Error(t, err, "no mode saved after an unanswered %s", request)
	}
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

// The clock of a machine without a battery can be behind after a power cut,
// until it is corrected from the network.
func TestRestartWithTheClockSetBack(t *testing.T) {
	lit := func() (hap.Store, *fakeFire) {
		store := hap.NewMemStore()
		fire := &fakeFire{on: true, room: 20, target: 26}
		start(store, fire, t0).pollAfter(0)
		return store, fire
	}

	t.Run("the run limit counts from the restart", func(t *testing.T) {
		store, fire := lit()
		tc := start(store, fire, t0.Add(-5*time.Minute))
		tc.pollAfter(0)
		tc.pollAfter(maxRunTime - time.Second)
		assert.Empty(t, fire.commands)
		tc.pollAfter(time.Second)
		assert.Equal(t, []string{"off"}, fire.commands)
	})

	t.Run("the saved start is kept for when the clock is right", func(t *testing.T) {
		store, fire := lit()
		start(store, fire, t0.Add(-5*time.Minute)).pollAfter(0)

		tc := start(store, fire, t0.Add(30*time.Minute))
		tc.pollAfter(0)
		tc.pollAfter(90*time.Minute - time.Second)
		assert.Empty(t, fire.commands)
		tc.pollAfter(time.Second)
		assert.Equal(t, []string{"off"}, fire.commands, "2 hours after it was lit")
	})
}

// While the tile shows a mode, turning the fire off in the Home app reaches
// the fire; HomeKit does not deliver Off to a tile that already shows Off.
func TestTileShowsTheModeWhileHeldAndWhileLighting(t *testing.T) {
	// After the relight, this fire never reports that it is on.
	fire := &fakeFire{on: true, room: 27, target: 26, lightFor: 1000}
	tc := start(hap.NewMemStore(), fire, t0)
	tile := func() [2]int {
		th := tc.accessory.Thermostat
		return [2]int{th.TargetHeatingCoolingState.Value(), th.CurrentHeatingCoolingState.Value()}
	}
	heatIdle := [2]int{characteristic.TargetHeatingCoolingStateHeat, characteristic.CurrentHeatingCoolingStateOff}
	off := [2]int{characteristic.TargetHeatingCoolingStateOff, characteristic.CurrentHeatingCoolingStateOff}

	tc.pollAfter(0)
	assert.Equal(t, heatIdle, tile(), "held off")

	fire.room = 25
	tc.pollAfter(overtempMinOff)
	assert.Equal(t, []string{"off", "on"}, fire.commands)
	assert.Equal(t, heatIdle, tile(), "lighting")
	tc.pollAfter(lightingGrace - time.Second)
	assert.Equal(t, heatIdle, tile(), "still within the time a fire takes to light")
	tc.pollAfter(time.Second)
	assert.Equal(t, off, tile(), "it did not light")
}

// Writes go through the characteristics, as from the Home app, to the fire.
func TestHomeKitWritesReachTheFire(t *testing.T) {
	store := hap.NewMemStore()
	fire := &fakeFire{room: 20, target: 26}
	tc := start(store, fire, t0)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		tc.Run(ctx)
		close(stopped)
	}()
	defer func() {
		cancel()
		<-stopped
	}()

	// Each write returns once Run has handled it.
	req := httptest.NewRequest(http.MethodPut, "/characteristics", nil)
	state := tc.accessory.Thermostat.TargetHeatingCoolingState
	write := func(v int) {
		_, status := state.SetValueRequest(v, req)
		assert.Equal(t, 0, status)
	}
	savedMode := func() string {
		mode, _ := store.Get(modeStoreKey)
		return string(mode)
	}

	write(characteristic.TargetHeatingCoolingStateAuto)
	assert.Equal(t, []string{"on"}, fire.commands)
	assert.Equal(t, "auto", savedMode())

	write(characteristic.TargetHeatingCoolingStateHeat)
	assert.Equal(t, []string{"on"}, fire.commands)
	assert.Equal(t, "heat", savedMode())

	_, status := tc.accessory.Thermostat.TargetTemperature.SetValueRequest(22.0, req)
	assert.Equal(t, 0, status)
	assert.EqualValues(t, 22, fire.target)

	write(characteristic.TargetHeatingCoolingStateOff)
	assert.Equal(t, []string{"on", "off"}, fire.commands)
}
