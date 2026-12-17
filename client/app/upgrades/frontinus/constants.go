package frontinus

import (
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/piplabs/story/client/app/keepers"
	"github.com/piplabs/story/client/app/upgrades"
	"github.com/piplabs/story/lib/errors"
	"github.com/piplabs/story/lib/log"
	"github.com/piplabs/story/lib/netconf"
)

// UpgradeName is the on-chain name for the v1.9.0 upgrade.
const UpgradeName = netconf.Frontinus

// Fork schedules the v1.9.0 plan at the compiled height. This line has no
// handler for it, so x/upgrade halts every node at that height and operators
// switch to the v1.9.x binary, which performs the upgrade.
var Fork = upgrades.Fork{
	UpgradeName:    UpgradeName,
	UpgradeInfo:    "active validator set reduction, cubic staking weight, extra emission and rewards multipliers",
	BeginForkLogic: func(_ sdk.Context, _ *keepers.Keepers) {},
}

// GetUpgradeHeight returns false for a chain that has not registered the fork.
func GetUpgradeHeight(ctx sdk.Context) (int64, bool) {
	height, err := netconf.GetUpgradeHeight(ctx.ChainID(), UpgradeName)
	if err != nil {
		if !errors.Is(err, netconf.ErrUnknownUpgrade) && !errors.Is(err, netconf.ErrUnknownChainID) {
			log.Error(ctx, "Failed to get upgrade height", err,
				"chain_id", ctx.ChainID(), "upgrade_name", UpgradeName)
		}

		return 0, false
	}

	return height, true
}
