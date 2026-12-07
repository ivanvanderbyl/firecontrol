package homekit

import (
	"testing"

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
