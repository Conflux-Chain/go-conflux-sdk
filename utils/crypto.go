// Copyright 2019 Conflux Foundation. All rights reserved.
// Conflux is free software and distributed under GNU General Public License.
// See http://www.gnu.org/licenses/

package utils

import (
	"encoding/hex"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/pkg/errors"
)

// PublicKeyToCommonAddress generate address from public key
//
// Account address in conflux starts with '0x1'
func PublicKeyToCommonAddress(publicKey string) (common.Address, error) {

	if Has0xPrefix(publicKey) {
		publicKey = publicKey[2:]
	}

	pubKeyBytes, err := hex.DecodeString(publicKey)
	if err != nil {
		return common.Address{}, errors.WithStack(err)
	}

	if len(pubKeyBytes) == 64 {
		pubKeyBytes = append([]byte{0x04}, pubKeyBytes...)
	}

	pub, err := crypto.UnmarshalPubkey(pubKeyBytes)
	if err != nil {
		return common.Address{}, errors.WithStack(err)
	}

	addr := crypto.PubkeyToAddress(*pub)
	addr[0] = addr[0]&0x1f | 0x10
	return addr, nil
}

// PrivateKeyToPublicKey calculates public key from private key, and panics if the private key is invalid.
//
// Deprecated: use PrivateKeyToPublicKeyWithError instead.
func PrivateKeyToPublicKey(privateKey string) string {
	pubKey, err := PrivateKeyToPublicKeyWithError(privateKey)
	if err != nil {
		panic(err)
	}
	return pubKey
}

// PrivateKeyToPublicKeyWithError calculates public key from private key, and returns error if the private key is invalid.
func PrivateKeyToPublicKeyWithError(privateKey string) (string, error) {
	if Has0xPrefix(privateKey) {
		privateKey = privateKey[2:]
	}

	key, err := crypto.HexToECDSA(privateKey)
	if err != nil {
		return "", errors.Wrap(err, "invalid private key")
	}

	pubKeyBytes := crypto.FromECDSAPub(&key.PublicKey)
	pubKey := hexutil.Encode(pubKeyBytes[1:])

	return pubKey, nil
}

// Keccak256 hashes hex string by keccak256 and returns it's hash value
func Keccak256(hexStr string) (string, error) {
	if !strings.HasPrefix(hexStr, "0x") {
		return "", errors.New("input must start with 0x")
	}

	bytes, err := hex.DecodeString(hexStr[2:])
	if err != nil {
		return "", err
	}

	hash := crypto.Keccak256(bytes)
	return "0x" + hex.EncodeToString(hash), nil
}
