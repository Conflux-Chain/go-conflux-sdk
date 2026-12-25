package cfxaddress

import (
	"testing"

	"gotest.tools/assert"
)

func TestNetworkTypeStrictPrefix(t *testing.T) {
	valid := map[string]uint32{"cfx": 1029, "cfxtest": 1, "net0": 0, "net17": 17, "net4294967295": 4294967295}
	for prefix, id := range valid {
		networkType, err := NewNetworkType(prefix)
		assert.NilError(t, err, prefix)
		actual, err := networkType.ToNetworkID()
		assert.NilError(t, err, prefix)
		assert.Equal(t, id, actual)
		assert.Equal(t, networkType, NewNetworkTypeByID(id))
	}

	invalid := []string{"net1", "net1029", "net00", "net017", "net0x405", "net0b1", "net", "net-1", "net+17", "net1_7", "net4294967296", "bch", ""}
	for _, prefix := range invalid {
		_, err := NewNetworkType(prefix)
		assert.Assert(t, err != nil, prefix)
		_, err = NetworkType(prefix).ToNetworkID()
		assert.Assert(t, err != nil, prefix)
	}
}

func TestNewAddressWithInvalidPrefix(t *testing.T) {
	address := MustNewFromHex("0x1a2f80341409639ea6a35bbcab8299066109aa55", 1029)
	for _, prefix := range []NetworkType{"net1029", "net1", "net017", "net0x405"} {
		checksum, err := CalcChecksum(prefix, address.GetBody())
		assert.NilError(t, err)
		_, err = NewFromBase32(prefix.String() + ":" + address.GetBody().String() + checksum.String())
		assert.ErrorContains(t, err, "network")
	}
}

func TestCompleteByNetworkID(t *testing.T) {
	hexAddress := "0x1a2f80341409639ea6a35bbcab8299066109aa55"

	// not specified
	address := MustNewFromHex(hexAddress)
	assert.NilError(t, address.CompleteByNetworkID(1))
	_, networkID := address.ToHex()
	assert.Equal(t, uint32(1), networkID)
	expect := MustNewFromHex(hexAddress, 1)
	assert.Assert(t, address.Equals(&expect))

	// same network, and unspecified network
	assert.NilError(t, address.CompleteByNetworkID(1))
	assert.NilError(t, address.CompleteByNetworkID(0))

	// different network
	assert.ErrorContains(t, address.CompleteByNetworkID(1029), "mismatch")
	assert.Assert(t, address.Equals(&expect))

	var null *Address
	assert.NilError(t, null.CompleteByNetworkID(1))
}
