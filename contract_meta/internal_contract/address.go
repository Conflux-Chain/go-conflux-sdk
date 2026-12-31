package internalcontract

import (
	sdk "github.com/Conflux-Chain/go-conflux-sdk"
	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/pkg/errors"
)

// toCommonAddresses converts addresses to the arguments of contract methods, which don't contain the network, and returns
// error if any of them belongs to a network other than the one of client.
func toCommonAddresses(client sdk.ClientOperator, addresses ...types.Address) ([]common.Address, error) {
	networkID, err := client.GetNetworkID()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get network ID")
	}

	result := make([]common.Address, 0, len(addresses))
	for _, address := range addresses {
		if err := address.CompleteByNetworkID(networkID); err != nil {
			return nil, err
		}
		commonAddress, _, err := address.ToCommon()
		if err != nil {
			return nil, err
		}
		result = append(result, commonAddress)
	}
	return result, nil
}

func toCommonAddress(client sdk.ClientOperator, address types.Address) (common.Address, error) {
	addresses, err := toCommonAddresses(client, address)
	if err != nil {
		return common.Address{}, err
	}
	return addresses[0], nil
}
