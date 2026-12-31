package cfxaddress

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// An account must have only one valid base32 address in a network, even if the checksum of the others is correct.
func TestRejectNonCanonicalBase32(t *testing.T) {
	address := MustNewFromHex("0x1a2f80341409639ea6a35bbcab8299066109aa55", 1029)

	encode := func(change func(body *Body)) string {
		body := address.GetBody()
		change(&body)
		checksum, err := CalcChecksum(address.GetNetworkType(), body)
		assert.NoError(t, err)
		return address.GetNetworkType().String() + ":" + body.String() + checksum.String()
	}

	canonical := encode(func(*Body) {})
	assert.Equal(t, address.MustGetBase32Address(), canonical)
	parsed, err := NewFromBase32(canonical)
	assert.NoError(t, err)
	assert.Equal(t, address, parsed)

	for name, change := range map[string]func(body *Body){
		"version type":     func(body *Body) { body[0] |= 0x01 },
		"version reserved": func(body *Body) { body[0] |= 0x10 },
		"version size":     func(body *Body) { body[1] |= 0x04 },
		"padding":          func(body *Body) { body[33] |= 0x01 },
	} {
		_, err := NewFromBase32(encode(change))
		assert.ErrorContains(t, err, "must be 0", name)
		var unmarshalled Address
		assert.Error(t, unmarshalled.UnmarshalText([]byte(encode(change))), name)
	}
}

func TestNewChecksNetwork(t *testing.T) {
	const hex = "0x1a2f80341409639ea6a35bbcab8299066109aa55"
	mainnet := MustNewFromHex(hex, 1029)

	for _, networkID := range [][]uint32{nil, {0}, {1029}} {
		address, err := New(mainnet.String(), networkID...)
		assert.NoError(t, err)
		assert.Equal(t, mainnet, address)
	}

	_, err := New(mainnet.String(), 1)
	assert.ErrorContains(t, err, "mismatch")
	assert.Panics(t, func() { MustNew(mainnet.String(), 1) })

	// the network is not specified
	unspecified := MustNewFromHex(hex, 0)
	for _, input := range []string{hex, unspecified.String()} {
		address, err := New(input, 1029)
		assert.NoError(t, err)
		assert.Equal(t, mainnet, address)
	}
}
