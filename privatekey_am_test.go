package sdk

import (
	"testing"

	"github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"
	"github.com/stretchr/testify/assert"
)

func TestPrivatekeyAccountManagerInterface(t *testing.T) {
	var _ AccountManagerOperator = NewPrivatekeyAccountManager(nil, 1)
}

func TestPrivatekeyAccountManagerExport(t *testing.T) {
	key := "0x0101010101010101010101010101010101010101010101010101010101010101"
	am := NewPrivatekeyAccountManager([]string{key}, 1)

	exported, err := am.Export(am.List()[0], "")
	assert.NoError(t, err)
	assert.Equal(t, key, exported)

	_, err = am.Export(cfxaddress.MustNewFromHex("0x15359711FDDfe27c6009F63C9E0A5d26cC78ED44"), "")
	assert.Error(t, err)
}

func TestNewPrivatekeyAccountManagerWithError(t *testing.T) {
	key1 := "0x0101010101010101010101010101010101010101010101010101010101010101"
	key2 := "0x0202020202020202020202020202020202020202020202020202020202020202"

	am, err := NewPrivatekeyAccountManagerWithError([]string{key1, key2}, 1)
	assert.NoError(t, err)
	assert.Len(t, am.List(), 2)
	exported, err := am.Export(am.List()[0], "")
	assert.NoError(t, err)
	assert.Equal(t, key1, exported)

	for _, invalid := range []string{"", "0x", key1[:len(key1)-2], "0xzz"} {
		am, err = NewPrivatekeyAccountManagerWithError([]string{key2, invalid}, 1)
		assert.ErrorContains(t, err, "index 1")
		assert.Nil(t, am)
	}
}
