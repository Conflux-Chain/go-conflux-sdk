// Copyright 2019 Conflux Foundation. All rights reserved.
// Conflux is free software and distributed under GNU General Public License.
// See http://www.gnu.org/licenses/

package sdk

import (
	"crypto/ecdsa"
	crand "crypto/rand"
	"encoding/hex"
	"io/ioutil"
	"sync"
	"time"

	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"
	sdkErrors "github.com/Conflux-Chain/go-conflux-sdk/types/errors"
	"github.com/Conflux-Chain/go-conflux-sdk/utils"
	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/accounts/keystore"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/pkg/errors"
)

const (
	errMsgFromAddressEmpty = "from address not specified"
	errMsgCalculateTxHash  = "failed to calculate tx hash"
	errMsgSignTx           = "failed to sign tx hash"
	errMsgEncodeSignature  = "failed to encode tx signature"
)

var (
	emptyAccount = accounts.Account{}
)

// AccountManager manages Conflux accounts.
type AccountManager struct {
	ks *keystore.KeyStore
	// cfxAddressDic map[string]accounts.Account
	cfxAddressDic sync.Map
	networkID     uint32
}

// NewAccountManager creates an instance of AccountManager
// based on the keystore directory "keydir".
func NewAccountManager(keydir string, networkID uint32) *AccountManager {
	am := new(AccountManager)
	am.networkID = networkID

	am.ks = keystore.NewKeyStore(keydir, keystore.StandardScryptN, keystore.StandardScryptP)

	for _, account := range am.ks.Accounts() {
		addr := getCfxUserAddress(account, networkID)
		am.cfxAddressDic.Store(addr.GetHexAddress(), account)
	}

	return am
}

// Create creates a new account and puts the keystore file into keystore directory
func (m *AccountManager) Create(passphrase string) (address types.Address, err error) {
	account, err := m.ks.NewAccount(passphrase)
	if err != nil {
		return address, err
	}

	addr := getCfxUserAddress(account, m.networkID)
	m.cfxAddressDic.Store(addr.GetHexAddress(), account)
	return addr, nil
}

// CreateEthCompatible creates a new account compatible with eth and puts the keystore file into keystore directory
func (m *AccountManager) CreateEthCompatible(passphrase string) (address types.Address, err error) {
	for {
		privateKeyECDSA, err := ecdsa.GenerateKey(crypto.S256(), crand.Reader)
		if err != nil {
			return address, err
		}

		addr := crypto.PubkeyToAddress(privateKeyECDSA.PublicKey)

		if addr.Bytes()[0]&0xf0 == 0x10 {
			account, err := m.ks.ImportECDSA(privateKeyECDSA, passphrase)
			if err != nil {
				return address, err
			}

			address = getCfxUserAddress(account, m.networkID)
			m.cfxAddressDic.Store(address.GetHexAddress(), account)
			return address, nil
		}
	}
}

// Import imports account from external key file to keystore directory.
// Returns error if the account already exists.
func (m *AccountManager) Import(keyFile, passphrase, newPassphrase string) (address types.Address, err error) {
	keyJSON, err := ioutil.ReadFile(keyFile)
	if err != nil {
		return address, errors.Wrapf(err, "failed to read key file %v", keyFile)
	}

	key, err := keystore.DecryptKey(keyJSON, passphrase)
	if err != nil {
		return address, errors.Wrap(err, "failed to decrypt key with passphrase")
	}

	if m.ks.HasAddress(key.Address) {
		return address, errors.Errorf("account already exists: %v", keyFile)
	}

	account, err := m.ks.Import(keyJSON, passphrase, newPassphrase)
	if err != nil {
		return address, errors.Wrap(err, "failed to import account into keystore")
	}

	address = getCfxUserAddress(account, m.networkID)
	m.cfxAddressDic.Store(address.GetHexAddress(), account)
	return
}

// ImportKey import account from private key hex string and save to keystore directory
func (m *AccountManager) ImportKey(keyString string, passphrase string) (address types.Address, err error) {
	if utils.Has0xPrefix(keyString) {
		keyString = keyString[2:]
	}

	privateKey, err := crypto.HexToECDSA(keyString)
	if err != nil {
		return address, errors.Wrap(err, "invalid HEX format of private key")
	}

	account, err := m.ks.ImportECDSA(privateKey, passphrase)
	if err != nil {
		return address, errors.Wrap(err, "failed to import private key into keystore")
	}

	address = getCfxUserAddress(account, m.networkID)
	m.cfxAddressDic.Store(address.GetHexAddress(), account)
	return
}

// Export exports private key string of address
func (m *AccountManager) Export(address types.Address, passphrase string) (string, error) {

	a, err := m.account(address)
	if err != nil {
		return "", err
	}

	keyjson, err := m.ks.Export(a, passphrase, passphrase)
	if err != nil {
		return "", errors.Wrap(err, "failed to export account")
	}

	key, err := keystore.DecryptKey(keyjson, passphrase)
	if err != nil {
		return "", errors.Wrap(err, "failed to decrypt key file")
	}

	keystr := hex.EncodeToString(crypto.FromECDSA(key.PrivateKey))
	return "0x" + keystr, nil
}

// Delete deletes the specified account and remove the keystore file from keystore directory. The account can't be used to
// sign any more even if it's unlocked.
func (m *AccountManager) Delete(address types.Address, passphrase string) error {
	account, err := m.account(address)
	if err != nil {
		return err
	}
	if err := m.ks.Delete(account, passphrase); err != nil {
		return err
	}

	// The keystore keeps the private key of unlocked account in memory after deleting it
	m.cfxAddressDic.Delete(address.GetHexAddress())
	return m.ks.Lock(account.Address)
}

// Update updates the passphrase of specified account.
func (m *AccountManager) Update(address types.Address, passphrase, newPassphrase string) error {
	account, err := m.account(address)
	if err != nil {
		return err
	}
	return m.ks.Update(account, passphrase, newPassphrase)
}

// List lists all accounts in keystore directory.
func (m *AccountManager) List() []types.Address {
	result := make([]types.Address, 0)

	for _, account := range m.ks.Accounts() {
		cfxAddress := getCfxUserAddress(account, m.networkID)
		result = append(result, cfxAddress)
	}

	return result
}

func (m *AccountManager) Contains(address types.Address) bool {
	_, err := m.account(address)
	return err == nil
}

// GetDefault return first account in keystore directory
func (m *AccountManager) GetDefault() (*types.Address, error) {
	list := m.List()
	if len(list) > 0 {
		return &list[0], nil
	}

	return nil, errors.New("no account found")
}

func (m *AccountManager) account(address types.Address) (accounts.Account, error) {
	realAccount, ok := m.cfxAddressDic.Load(address.GetHexAddress())
	if !ok {
		return emptyAccount, sdkErrors.NewAccountNotFoundError(address)
	}

	return realAccount.(accounts.Account), nil
}

func (m *AccountManager) Exists(address types.Address) bool {
	_, ok := m.cfxAddressDic.Load(address.GetHexAddress())
	return ok
}

// Unlock unlocks the specified account indefinitely.
func (m *AccountManager) Unlock(address types.Address, passphrase string) error {
	account, err := m.account(address)
	if err != nil {
		return err
	}
	return m.ks.Unlock(account, passphrase)
}

// UnlockDefault unlocks the default account indefinitely.
func (m *AccountManager) UnlockDefault(passphrase string) error {
	defaultAccount, err := m.GetDefault()
	if err != nil {
		return err
	}
	return m.Unlock(*defaultAccount, passphrase)
}

// TimedUnlock unlocks the specified account for a period of time.
func (m *AccountManager) TimedUnlock(address types.Address, passphrase string, timeout time.Duration) error {
	account, err := m.account(address)
	if err != nil {
		return err
	}
	return m.ks.TimedUnlock(account, passphrase, timeout)
}

// TimedUnlockDefault unlocks the specified account for a period of time.
func (m *AccountManager) TimedUnlockDefault(passphrase string, timeout time.Duration) error {
	defaultAccount, err := m.GetDefault()
	if err != nil {
		return err
	}
	return m.TimedUnlock(*defaultAccount, passphrase, timeout)
}

// Lock locks the specified account.
func (m *AccountManager) Lock(address types.Address) error {
	// The keystore is indexed by the original address of the account, which may be different from the conflux address
	account, err := m.account(address)
	if err != nil {
		return err
	}
	return m.ks.Lock(account.Address)
}

// checkSenderNetwork returns error if the network of the sender is specified and different from the one of account manager.
func checkSenderNetwork(from types.Address, networkID uint32) error {
	return errors.Wrap(from.CompleteByNetworkID(networkID), "invalid from address")
}

// sender returns the account to sign the transaction sent from the address.
func (m *AccountManager) sender(from types.Address) (accounts.Account, error) {
	if err := checkSenderNetwork(from, m.networkID); err != nil {
		return emptyAccount, err
	}
	return m.account(from)
}

// SignTransaction signs tx and returns its RLP encoded data.
func (m *AccountManager) SignTransaction(tx types.UnsignedTransaction) ([]byte, error) {
	// tx.ApplyDefault()
	if tx.From == nil {
		return nil, errors.New(errMsgFromAddressEmpty)
	}

	account, err := m.sender(*tx.From)
	if err != nil {
		return nil, err
	}

	hash, err := tx.Hash()
	if err != nil {
		return nil, errors.Wrap(err, errMsgCalculateTxHash)
	}

	sig, err := m.ks.SignHash(account, hash)
	if err != nil {
		return nil, errors.Wrap(err, errMsgSignTx)
	}

	encoded, err := tx.EncodeWithSignature(sig[64], sig[0:32], sig[32:64])
	if err != nil {
		return nil, errors.Wrap(err, errMsgEncodeSignature)
	}

	return encoded, nil
}

// SignAndEcodeTransactionWithPassphrase signs tx with given passphrase and return its RLP encoded data.
func (m *AccountManager) SignAndEcodeTransactionWithPassphrase(tx types.UnsignedTransaction, passphrase string) ([]byte, error) {
	// tx.ApplyDefault()
	if tx.From == nil {
		return nil, errors.New(errMsgFromAddressEmpty)
	}

	account, err := m.sender(*tx.From)
	if err != nil {
		return nil, err
	}

	hash, err := tx.Hash()
	if err != nil {
		return nil, errors.Wrap(err, errMsgCalculateTxHash)
	}

	sig, err := m.ks.SignHashWithPassphrase(account, passphrase, hash)
	if err != nil {
		return nil, errors.Wrap(err, errMsgSignTx)
	}

	encoded, err := tx.EncodeWithSignature(sig[64], sig[0:32], sig[32:64])
	if err != nil {
		return nil, errors.Wrap(err, errMsgEncodeSignature)
	}

	return encoded, nil
}

// SignTransactionWithPassphrase signs tx with given passphrase and returns a transction with signature
func (m *AccountManager) SignTransactionWithPassphrase(tx types.UnsignedTransaction, passphrase string) (types.SignedTransaction, error) {
	// tx.ApplyDefault()
	empty := types.SignedTransaction{}
	if tx.From == nil {
		return empty, errors.New(errMsgFromAddressEmpty)
	}

	account, err := m.sender(*tx.From)
	if err != nil {
		return empty, err
	}

	hash, err := tx.Hash()
	if err != nil {
		return empty, errors.Wrap(err, errMsgCalculateTxHash)
	}

	sig, err := m.ks.SignHashWithPassphrase(account, passphrase, hash)
	if err != nil {
		return empty, errors.Wrap(err, errMsgSignTx)
	}

	signdTx := types.SignedTransaction{}
	signdTx.UnsignedTransaction = tx
	signdTx.V = sig[64]
	signdTx.R = sig[0:32]
	signdTx.S = sig[32:64]

	return signdTx, nil
}

// Sign signs tx by passphrase and returns the signature
func (m *AccountManager) Sign(tx types.UnsignedTransaction, passphrase string) (v byte, r, s []byte, err error) {
	// tx.ApplyDefault()
	if tx.From == nil {
		return 0, nil, nil, errors.New(errMsgFromAddressEmpty)
	}

	account, err := m.sender(*tx.From)
	if account == emptyAccount {
		return 0, nil, nil, err
	}

	hash, err := tx.Hash()
	if err != nil {
		return 0, nil, nil, errors.Wrap(err, errMsgCalculateTxHash)
	}

	sig, err := m.ks.SignHashWithPassphrase(account, passphrase, hash)
	if err != nil {
		return 0, nil, nil, errors.Wrap(err, errMsgSignTx)
	}
	v = sig[64]
	r = sig[0:32]
	s = sig[32:64]
	return v, r, s, nil
}

func getCfxUserAddress(account accounts.Account, networkID uint32) cfxaddress.Address {
	account.Address[0] = account.Address[0]&0x1f | 0x10
	cfxAddress := cfxaddress.MustNewFromCommon(account.Address, networkID)
	return cfxAddress
}
