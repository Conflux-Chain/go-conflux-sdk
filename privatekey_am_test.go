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
