package internalcontract

import (
	"math/big"

	sdk "github.com/Conflux-Chain/go-conflux-sdk"
	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"
	"github.com/ethereum/go-ethereum/common"
	"github.com/pkg/errors"
)

// Sponsor represents SponsorWhitelistControl contract
type Sponsor struct {
	sdk.Contract
}

// NewSponsor gets the SponsorWhitelistControl contract object
func NewSponsor(client sdk.ClientOperator) (s Sponsor, err error) {
	address, err := getSponsorHexAddress(client)
	if err != nil {
		return s, errors.Wrap(err, "failed to get sponsor contract address")
	}
	contract, err := sdk.NewContract([]byte(getSponsorAbi()), client, &address)
	if err != nil {
		return s, errors.Wrap(err, "failed to new sponsor contract")
	}
	return Sponsor{Contract: *contract}, nil
}

// GetSponsorForGas gets gas sponsor address of specific contract
func (s *Sponsor) GetSponsorForGas(option *types.ContractMethodCallOption, contractAddr types.Address) (address types.Address, err error) {
	var tmp *common.Address = &common.Address{}
	contractAddrComm, err := toCommonAddress(s.Client, contractAddr)
	if err != nil {
		return address, err
	}
	err = s.Call(option, tmp, "getSponsorForGas", contractAddrComm)
	if err != nil {
		return
	}
	address = cfxaddress.MustNewFromCommon(*tmp)
	err = address.CompleteByClient(s.Client)
	return
}

// GetSponsoredBalanceForGas gets current Sponsored Balance for gas
func (s *Sponsor) GetSponsoredBalanceForGas(option *types.ContractMethodCallOption, contractAddr types.Address) (*big.Int, error) {
	balance := big.NewInt(0)
	contractAddrComm, err := toCommonAddress(s.Client, contractAddr)
	if err != nil {
		return nil, err
	}
	err = s.Call(option, &balance, "getSponsoredBalanceForGas", contractAddrComm)
	if err != nil {
		return nil, err
	}
	return balance, nil
}

// GetSponsoredGasFeeUpperBound gets current Sponsored Gas fee upper bound
func (s *Sponsor) GetSponsoredGasFeeUpperBound(option *types.ContractMethodCallOption, contractAddr types.Address) (*big.Int, error) {
	gasFee := big.NewInt(0)
	contractAddrComm, err := toCommonAddress(s.Client, contractAddr)
	if err != nil {
		return nil, err
	}
	err = s.Call(option, &gasFee, "getSponsoredGasFeeUpperBound", contractAddrComm)
	if err != nil {
		return nil, err
	}
	return gasFee, nil
}

// GetSponsorForCollateral gets collateral sponsor address
func (s *Sponsor) GetSponsorForCollateral(option *types.ContractMethodCallOption, contractAddr types.Address) (address types.Address, err error) {
	var sponsor *common.Address = &common.Address{}
	contractAddrComm, err := toCommonAddress(s.Client, contractAddr)
	if err != nil {
		return address, err
	}
	err = s.Call(option, sponsor, "getSponsorForCollateral", contractAddrComm)
	if err != nil {
		return
	}
	address = cfxaddress.MustNewFromCommon(*sponsor)
	err = address.CompleteByClient(s.Client)
	return
}

// GetSponsoredBalanceForCollateral gets current Sponsored Balance for collateral
func (s *Sponsor) GetSponsoredBalanceForCollateral(option *types.ContractMethodCallOption, contractAddr types.Address) (*big.Int, error) {
	sponsoredBalance := big.NewInt(0)
	contractAddrComm, err := toCommonAddress(s.Client, contractAddr)
	if err != nil {
		return nil, err
	}
	err = s.Call(option, &sponsoredBalance, "getSponsoredBalanceForCollateral", contractAddrComm)
	if err != nil {
		return nil, err
	}
	return sponsoredBalance, nil
}

// IsWhitelisted checks if a user is in a contract's whitelist
func (s *Sponsor) IsWhitelisted(option *types.ContractMethodCallOption, contractAddr types.Address, userAddr types.Address) (bool, error) {
	sponsoredBalance := false
	contractAddrComm, err := toCommonAddress(s.Client, contractAddr)
	if err != nil {
		return false, err
	}
	userAddrComm, err := toCommonAddress(s.Client, userAddr)
	if err != nil {
		return false, err
	}
	err = s.Call(option, &sponsoredBalance, "isWhitelisted", contractAddrComm, userAddrComm)
	if err != nil {
		return false, err
	}
	return sponsoredBalance, nil
}

// IsAllWhitelisted checks if all users are in a contract's whitelist
func (s *Sponsor) IsAllWhitelisted(option *types.ContractMethodCallOption, contractAddr types.Address) (bool, error) {
	result := false
	contractAddrComm, err := toCommonAddress(s.Client, contractAddr)
	if err != nil {
		return false, err
	}
	err = s.Call(option, &result, "isAllWhitelisted", contractAddrComm)
	if err != nil {
		return false, err
	}
	return result, nil
}

func (s *Sponsor) GetAvailableStoragePoints(option *types.ContractMethodCallOption, address types.Address) (*big.Int, error) {
	var result *big.Int
	addressComm, err := toCommonAddress(s.Client, address)
	if err != nil {
		return nil, err
	}
	err = s.Call(option, &result, "getAvailableStoragePoints", addressComm)
	if err != nil {
		return nil, err
	}
	return result, nil
}

// AddPrivilegeByAdmin for admin adds user to whitelist
func (s *Sponsor) AddPrivilegeByAdmin(option *types.ContractMethodSendOption, contractAddr types.Address, userAddresses []types.Address) (types.Hash, error) {
	userAddressesComm, err := toCommonAddresses(s.Client, userAddresses...)
	if err != nil {
		return "", err
	}
	contractAddrComm, err := toCommonAddress(s.Client, contractAddr)
	if err != nil {
		return "", err
	}
	return s.SendTransaction(option, "addPrivilegeByAdmin", contractAddrComm, userAddressesComm)
}

// RemovePrivilegeByAdmin for admin removes user from whitelist
func (s *Sponsor) RemovePrivilegeByAdmin(option *types.ContractMethodSendOption, contractAddr types.Address, userAddresses []types.Address) (types.Hash, error) {
	userAddressesComm, err := toCommonAddresses(s.Client, userAddresses...)
	if err != nil {
		return "", err
	}
	contractAddrComm, err := toCommonAddress(s.Client, contractAddr)
	if err != nil {
		return "", err
	}
	return s.SendTransaction(option, "removePrivilegeByAdmin", contractAddrComm, userAddressesComm)
}

// SetSponsorForGas for someone sponsor the gas cost for contract `contractAddr` with an `upper_bound` for a single transaction, it is payable
func (s *Sponsor) SetSponsorForGas(option *types.ContractMethodSendOption, contractAddr types.Address, upperBound *big.Int) (types.Hash, error) {
	contractAddrComm, err := toCommonAddress(s.Client, contractAddr)
	if err != nil {
		return "", err
	}
	return s.SendTransaction(option, "setSponsorForGas", contractAddrComm, upperBound)
}

// SetSponsorForCollateral for someone sponsor the storage collateral for contract `contractAddr`, it is payable
func (s *Sponsor) SetSponsorForCollateral(option *types.ContractMethodSendOption, contractAddr types.Address) (types.Hash, error) {
	contractAddrComm, err := toCommonAddress(s.Client, contractAddr)
	if err != nil {
		return "", err
	}
	return s.SendTransaction(option, "setSponsorForCollateral", contractAddrComm)
}

func getSponsorAbi() string {
	return `[
        {
            "inputs": [
                {
                    "internalType": "address[]",
                    "name": "",
                    "type": "address[]"
                }
            ],
            "name": "addPrivilege",
            "outputs": [],
            "stateMutability": "nonpayable",
            "type": "function"
        },
        {
            "inputs": [
                {
                    "internalType": "address",
                    "name": "contractAddr",
                    "type": "address"
                },
                {
                    "internalType": "address[]",
                    "name": "addresses",
                    "type": "address[]"
                }
            ],
            "name": "addPrivilegeByAdmin",
            "outputs": [],
            "stateMutability": "nonpayable",
            "type": "function"
        },
        {
            "inputs": [
                {
                    "internalType": "address",
                    "name": "contractAddr",
                    "type": "address"
                }
            ],
            "name": "getSponsorForCollateral",
            "outputs": [
                {
                    "internalType": "address",
                    "name": "",
                    "type": "address"
                }
            ],
            "stateMutability": "view",
            "type": "function"
        },
        {
            "inputs": [
                {
                    "internalType": "address",
                    "name": "contractAddr",
                    "type": "address"
                }
            ],
            "name": "getSponsorForGas",
            "outputs": [
                {
                    "internalType": "address",
                    "name": "",
                    "type": "address"
                }
            ],
            "stateMutability": "view",
            "type": "function"
        },
        {
            "inputs": [
                {
                    "internalType": "address",
                    "name": "contractAddr",
                    "type": "address"
                }
            ],
            "name": "getSponsoredBalanceForCollateral",
            "outputs": [
                {
                    "internalType": "uint256",
                    "name": "",
                    "type": "uint256"
                }
            ],
            "stateMutability": "view",
            "type": "function"
        },
        {
            "inputs": [
                {
                    "internalType": "address",
                    "name": "contractAddr",
                    "type": "address"
                }
            ],
            "name": "getSponsoredBalanceForGas",
            "outputs": [
                {
                    "internalType": "uint256",
                    "name": "",
                    "type": "uint256"
                }
            ],
            "stateMutability": "view",
            "type": "function"
        },
        {
            "inputs": [
                {
                    "internalType": "address",
                    "name": "contractAddr",
                    "type": "address"
                }
            ],
            "name": "getAvailableStoragePoints",
            "outputs": [
                {
                    "internalType": "uint256",
                    "name": "",
                    "type": "uint256"
                }
            ],
            "stateMutability": "view",
            "type": "function"
        },
        {
            "inputs": [
                {
                    "internalType": "address",
                    "name": "contractAddr",
                    "type": "address"
                }
            ],
            "name": "getSponsoredGasFeeUpperBound",
            "outputs": [
                {
                    "internalType": "uint256",
                    "name": "",
                    "type": "uint256"
                }
            ],
            "stateMutability": "view",
            "type": "function"
        },
        {
            "inputs": [
                {
                    "internalType": "address",
                    "name": "contractAddr",
                    "type": "address"
                }
            ],
            "name": "isAllWhitelisted",
            "outputs": [
                {
                    "internalType": "bool",
                    "name": "",
                    "type": "bool"
                }
            ],
            "stateMutability": "view",
            "type": "function"
        },
        {
            "inputs": [
                {
                    "internalType": "address",
                    "name": "contractAddr",
                    "type": "address"
                },
                {
                    "internalType": "address",
                    "name": "user",
                    "type": "address"
                }
            ],
            "name": "isWhitelisted",
            "outputs": [
                {
                    "internalType": "bool",
                    "name": "",
                    "type": "bool"
                }
            ],
            "stateMutability": "view",
            "type": "function"
        },
        {
            "inputs": [
                {
                    "internalType": "address[]",
                    "name": "",
                    "type": "address[]"
                }
            ],
            "name": "removePrivilege",
            "outputs": [],
            "stateMutability": "nonpayable",
            "type": "function"
        },
        {
            "inputs": [
                {
                    "internalType": "address",
                    "name": "contractAddr",
                    "type": "address"
                },
                {
                    "internalType": "address[]",
                    "name": "addresses",
                    "type": "address[]"
                }
            ],
            "name": "removePrivilegeByAdmin",
            "outputs": [],
            "stateMutability": "nonpayable",
            "type": "function"
        },
        {
            "inputs": [
                {
                    "internalType": "address",
                    "name": "contractAddr",
                    "type": "address"
                }
            ],
            "name": "setSponsorForCollateral",
            "outputs": [],
            "stateMutability": "payable",
            "type": "function"
        },
        {
            "inputs": [
                {
                    "internalType": "address",
                    "name": "contractAddr",
                    "type": "address"
                },
                {
                    "internalType": "uint256",
                    "name": "upperBound",
                    "type": "uint256"
                }
            ],
            "name": "setSponsorForGas",
            "outputs": [],
            "stateMutability": "payable",
            "type": "function"
        }
    ]
	`
}

func getSponsorHexAddress(client sdk.ClientOperator) (types.Address, error) {
	addr := cfxaddress.MustNewFromHex("0x0888000000000000000000000000000000000001")
	err := addr.CompleteByClient(client)
	return addr, err
}
