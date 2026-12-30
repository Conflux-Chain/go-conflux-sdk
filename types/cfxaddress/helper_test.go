package cfxaddress

import (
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
