package cfxaddress

import (
	"runtime"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
)

func TestFormatAddressStrToHex(t *testing.T) {
	const hex = "0x1a2f80341409639ea6a35bbcab8299066109aa55"
	address := MustNewFromHex(hex, 1029)

	for _, input := range []string{address.String(), address.MustGetVerboseBase32Address(), hex} {
		formatted := FormatAddressStrToHex(input)
		assert.Equal(t, hex, formatted)
		assert.Equal(t, address.MustGetCommonAddress(), common.HexToAddress(formatted))
	}
	assert.Equal(t, "", FormatAddressStrToHex(""))
}

func TestFormatInvalidAddressStrToHex(t *testing.T) {
	for _, input := range []string{"0", "c", "cfx:"} {
		func() {
			defer func() {
				err := recover()
				assert.NotNil(t, err, input)
				_, isRuntimeError := err.(runtime.Error)
				assert.False(t, isRuntimeError, "%v: %v", input, err)
			}()
			FormatAddressStrToHex(input)
		}()
	}
}
