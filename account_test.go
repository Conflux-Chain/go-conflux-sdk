package sdk

import (
	"reflect"
	"testing"

	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"
	"github.com/ethereum/go-ethereum/accounts"
	"github.com/stretchr/testify/assert"
)

func TestGetAccountMatchAddress(t *testing.T) {
	am := NewAccountManager("./tmp/keystore", 1)
	testNum := 10

	accounts := []accounts.Account{}
	existLen := len(am.List())
	if existLen < testNum {
		for i := 0; i < testNum-existLen; i++ {
			_, e := am.Create("123")
			if e != nil {
				t.Fatalf("failed to create account %v", e.Error())
			}
		}
	}

	addresses := am.List()
	for i := 0; i < testNum; i++ {
		account, _ := am.account(addresses[i])
		accounts = append(accounts, account)
	}

	for i := 0; i < testNum; i++ {
		if !reflect.DeepEqual(accounts[i].Address.Bytes()[1:], addresses[i].MustGetCommonAddress().Bytes()[1:]) {
			t.Fatalf("%v expect %x, actual %x", i, addresses[i].MustGetCommonAddress().Bytes()[1:], accounts[i].Address.Bytes()[1:])
		}
	}

	account, err := am.account(cfxaddress.MustNewFromHex("0x15359711FDDfe27c6009F63C9E0A5d26cC78ED44"))
	if err == nil {
		t.Fatalf("expect <not found> error, actual %v", account.Address)
	}
}

func newTxForSign(from types.Address) types.UnsignedTransaction {
	return types.UnsignedTransaction{
		UnsignedTransactionBase: types.UnsignedTransactionBase{
			From:         &from,
			Nonce:        types.NewBigInt(0),
			GasPrice:     types.NewBigInt(1),
			Gas:          types.NewBigInt(21000),
			Value:        types.NewBigInt(1),
			StorageLimit: types.NewUint64(0),
			EpochHeight:  types.NewUint64(1),
			ChainID:      types.NewUint(1),
		},
		To: &from,
	}
}

func TestLockAccount(t *testing.T) {
	am := NewAccountManager(t.TempDir(), 1)

	// the original address of the account is different from the conflux address
	address, err := am.ImportKey("0x0202020202020202020202020202020202020202020202020202020202020202", "123")
	assert.NoError(t, err)
	account, err := am.account(address)
	assert.NoError(t, err)
	assert.NotEqual(t, account.Address, address.MustGetCommonAddress())

	ethCompatible, err := am.CreateEthCompatible("123")
	assert.NoError(t, err)

	for _, addr := range []types.Address{address, ethCompatible} {
		assert.NoError(t, am.Unlock(addr, "123"))
		_, err = am.SignTransaction(newTxForSign(addr))
		assert.NoError(t, err)

		assert.NoError(t, am.Lock(addr))
		_, err = am.SignTransaction(newTxForSign(addr))
		assert.Error(t, err)
	}

	assert.Error(t, am.Lock(cfxaddress.MustNewFromHex("0x15359711FDDfe27c6009F63C9E0A5d26cC78ED44")))
}

func TestDeleteUnlockedAccount(t *testing.T) {
	const key = "0x0202020202020202020202020202020202020202020202020202020202020202"
	am := NewAccountManager(t.TempDir(), 1)
	address, err := am.ImportKey(key, "123")
	assert.NoError(t, err)
	assert.NoError(t, am.Unlock(address, "123"))

	// the account is still available if failed to delete
	assert.Error(t, am.Delete(address, "wrong"))
	_, err = am.SignTransaction(newTxForSign(address))
	assert.NoError(t, err)

	assert.NoError(t, am.Delete(address, "123"))
	_, err = am.SignTransaction(newTxForSign(address))
	assert.Error(t, err)
	assert.False(t, am.Contains(address))
	assert.Empty(t, am.List())

	// it's locked after importing again
	_, err = am.ImportKey(key, "123")
	assert.NoError(t, err)
	_, err = am.SignTransaction(newTxForSign(address))
	assert.Error(t, err)
}
