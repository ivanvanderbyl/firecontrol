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
