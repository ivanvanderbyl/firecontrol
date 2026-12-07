package homekit

import (
	"context"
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
		{"held, auto chosen is released", status(false, 24, 25), false, 10 * time.Minute, time.Hour, overtempRelease},
		{"heat, just under the run limit", status(true, 24, 25), true, notHeld, maxRunTime - time.Second, overtempNone},
		{"heat, run limit switches off", status(true, 24, 25), true, notHeld, maxRunTime, overtempTimeUp},
		{"auto, run limit switches off", status(true, 26, 25), false, notHeld, maxRunTime, overtempTimeUp},
		{"held at the run limit is not relit", status(false, 20, 25), true, 30 * time.Minute, maxRunTime, overtempTimeUp},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, overtempDecision(tt.status, tt.enabled, tt.heldFor, tt.runFor), tt.name)
	}
}
