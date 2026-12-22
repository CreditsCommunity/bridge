package credits

import (
	"context"
	"fmt"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// the most classes of one contract
const maxClasses = 256

// SmartContractCode is the deployed classes of a contract, in the order the node gives them (that of the
// deploy). ErrNotFound if the node does not know the contract.
func (n *Node) SmartContractCode(ctx context.Context, contract [32]byte) ([]*general.ByteCodeObject, error) {
	var r *api.SmartContractGetResult_
	err := n.query(ctx, func(c *api.APIClient) (err error) {
		r, err = c.SmartContractGet(context.Background(), contract[:])
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := checkStatus(r.Status); err != nil {
		return nil, err
	}
	if r.SmartContract == nil || r.SmartContract.SmartContractDeploy == nil {
		return nil, badResponse("no contract")
	}
	code := r.SmartContract.SmartContractDeploy.ByteCodeObjects
	if len(code) == 0 || len(code) > maxClasses {
		return nil, fmt.Errorf("%w: %d classes", ErrBadResponse, len(code))
	}
	for _, o := range code {
		if o == nil || o.Name == "" || len(o.ByteCode) == 0 {
			return nil, badResponse("class without name or byte code")
		}
	}
	return code, nil
}
