// Package addressutil checks and completes the network of addresses in requests. The inputs, which may be shared with
// users, are never changed. It returns error if any address belongs to another network.
package addressutil

import (
	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/pkg/errors"
)

// Complete returns a copy of the address of which the network is completed.
func Complete(address *types.Address, networkID uint32) (*types.Address, error) {
	if address == nil {
		return nil, nil
	}
	completed := *address
	if err := completed.CompleteByNetworkID(networkID); err != nil {
		return nil, err
	}
	return &completed, nil
}

func completeAll(addresses []types.Address, networkID uint32) ([]types.Address, error) {
	if addresses == nil {
		return nil, nil
	}
	completed := append([]types.Address{}, addresses...)
	for i := range completed {
		if err := completed[i].CompleteByNetworkID(networkID); err != nil {
			return nil, err
		}
	}
	return completed, nil
}

func completeAccessList(accessList types.AccessList, networkID uint32) (types.AccessList, error) {
	if accessList == nil {
		return nil, nil
	}
	completed := append(types.AccessList{}, accessList...)
	for i := range completed {
		if err := completed[i].Address.CompleteByNetworkID(networkID); err != nil {
			return nil, err
		}
	}
	return completed, nil
}

func completeRequest(from, to *types.Address, accessList types.AccessList, networkID uint32) (*types.Address, *types.Address, types.AccessList, error) {
	from, err := Complete(from, networkID)
	if err != nil {
		return nil, nil, nil, errors.Wrap(err, "invalid from address")
	}
	to, err = Complete(to, networkID)
	if err != nil {
		return nil, nil, nil, errors.Wrap(err, "invalid to address")
	}
	accessList, err = completeAccessList(accessList, networkID)
	if err != nil {
		return nil, nil, nil, errors.Wrap(err, "invalid address in access list")
	}
	return from, to, accessList, nil
}

// CompleteTransaction returns a copy of the transaction of which the addresses and chain ID are completed.
// It also returns error if the transaction belongs to another chain.
func CompleteTransaction(tx types.UnsignedTransaction, networkID, chainID uint32) (types.UnsignedTransaction, error) {
	var err error
	tx.From, tx.To, tx.AccessList, err = completeRequest(tx.From, tx.To, tx.AccessList, networkID)
	if err != nil {
		return types.UnsignedTransaction{}, err
	}
	if tx.ChainID == nil {
		tx.ChainID = types.NewUint(uint(chainID))
	}
	if uint64(*tx.ChainID) != uint64(chainID) {
		return types.UnsignedTransaction{}, errors.Errorf("chain ID mismatch, expect %v, actual %v", chainID, uint64(*tx.ChainID))
	}
	return tx, nil
}

// CompleteParam returns a copy of the RPC param of which the addresses are completed. The param without address is
// returned as it is.
func CompleteParam(param interface{}, networkID uint32) (interface{}, error) {
	var err error
	switch v := param.(type) {
	case types.Address:
		err = v.CompleteByNetworkID(networkID)
		return v, err
	case *types.Address:
		return Complete(v, networkID)
	case types.CallRequest:
		v.From, v.To, v.AccessList, err = completeRequest(v.From, v.To, v.AccessList, networkID)
		return v, err
	case *types.CallRequest:
		return CompleteParam(*v, networkID)
	case types.LogFilter:
		v.Address, err = completeAll(v.Address, networkID)
		return v, errors.Wrap(err, "invalid address in log filter")
	case types.TraceFilter:
		if v.FromAddress, err = completeAll(v.FromAddress, networkID); err != nil {
			return v, errors.Wrap(err, "invalid from address in trace filter")
		}
		v.ToAddress, err = completeAll(v.ToAddress, networkID)
		return v, errors.Wrap(err, "invalid to address in trace filter")
	}
	return param, nil
}
