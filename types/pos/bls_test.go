package postypes

import (
	"crypto/rand"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	bls12381 "github.com/kilic/bls12-381"
	"github.com/stretchr/testify/assert"
)

type testValidator struct {
	account common.Hash
	key     *big.Int
}

func newTestValidators(t *testing.T, count int) []testValidator {
	validators := make([]testValidator, count)
	for i := range validators {
		key, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 250))
		assert.NoError(t, err)
		validators[i] = testValidator{common.BigToHash(big.NewInt(int64(i + 1))), key.Add(key, big.NewInt(1))}
	}
	return validators
}

// newTestEpoch returns the signed epoch state and the unsigned uncompressed public keys of validators.
func newTestEpoch(epoch uint64, validators []testValidator) (*EpochState, map[common.Hash]hexutil.Bytes) {
	g1 := bls12381.NewG1()
	infos, keys := make(map[common.Hash]ValidatorConsensusInfo), make(map[common.Hash]hexutil.Bytes)
	for _, v := range validators {
		publicKey := g1.New()
		g1.MulScalarBig(publicKey, g1.One(), v.key)
		infos[v.account] = ValidatorConsensusInfo{PublicKey: g1.ToCompressed(publicKey), VotingPower: 1}
		keys[v.account] = g1.ToBytes(publicKey)
	}
	return &EpochState{
		Epoch: hexutil.Uint64(epoch),
		Verifier: ValidatorVerifier{
			AddressToValidatorInfo: infos,
			QuorumVotingPower:      hexutil.Uint64(len(validators)),
			TotalVotingPower:       hexutil.Uint64(len(validators)),
		},
	}, keys
}

func signTestLedger(t *testing.T, epoch uint64, next *EpochState, signers []testValidator) *LedgerInfoWithSignatures {
	info := &LedgerInfoWithSignatures{
		LedgerInfo: LedgerInfo{
			CommitInfo: BlockInfo{
				Epoch:           hexutil.Uint64(epoch),
				Id:              make([]byte, 32),
				ExecutedStateId: make([]byte, 32),
				NextEpochState:  next,
			},
			ConsensusDataHash: make([]byte, 32),
		},
		Signatures: make(map[common.Hash]hexutil.Bytes),
	}

	hash, err := hashToCurve(info.EncodeBCS())
	assert.NoError(t, err)
	g2 := bls12381.NewG2()
	aggregated := g2.Zero()
	for _, v := range signers {
		signature := g2.New()
		g2.MulScalarBig(signature, hash, v.key)
		g2.Add(aggregated, aggregated, signature)
		info.Signatures[v.account] = hexutil.Bytes{}
	}
	info.AggregatedSignature = g2.ToBytes(aggregated)
	return info
}

func TestVerifyLedgerInfoWithNextCommittee(t *testing.T) {
	current, honest, attacker := newTestValidators(t, 3), newTestValidators(t, 3), newTestValidators(t, 3)
	currentState, currentKeys := newTestEpoch(1, current)
	honestState, honestKeys := newTestEpoch(2, honest)
	_, attackerKeys := newTestEpoch(2, attacker)

	ledger := signTestLedger(t, 1, honestState, current)

	// the committee with the signed public keys
	ledger.NextEpochValidators = honestKeys
	ok, err := ledger.Verify(Committee{currentState, currentKeys})
	assert.NoError(t, err)
	assert.True(t, ok)
	committee, ok := ledger.NextCommittee()
	assert.True(t, ok)
	ok, err = signTestLedger(t, 2, nil, honest).Verify(committee)
	assert.NoError(t, err)
	assert.True(t, ok)

	// the uncompressed public keys are not signed, and replaced by the ones of attacker
	ledger.NextEpochValidators = attackerKeys
	ok, err = ledger.Verify(Committee{currentState, currentKeys})
	assert.NoError(t, err)
	assert.True(t, ok)
	committee, ok = ledger.NextCommittee()
	assert.True(t, ok)
	ok, err = signTestLedger(t, 2, nil, attacker).Verify(committee)
	assert.ErrorContains(t, err, "mismatch")
	assert.False(t, ok)
}
