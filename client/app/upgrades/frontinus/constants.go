package frontinus

import (
	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/piplabs/story/client/app/keepers"
	"github.com/piplabs/story/client/app/upgrades"
	"github.com/piplabs/story/lib/errors"
	"github.com/piplabs/story/lib/log"
	"github.com/piplabs/story/lib/netconf"
)

// UpgradeName is the on-chain name for the v1.9.0 upgrade.
//
// It lowers the active validator set to params.NewMaxValidators in evmstaking
// EndBlock at the fork height, and ships three tokenomics changes:
//  1. Cubic staking weight: each period delegation weighs
//     tokens * stake^2 * mult (in IP), stake being the delegator's total over
//     all token types, so a delegator weighs stake^3 * mult however it splits
//     its stake. The activation flag is set on the staking keeper from the app
//     PreBlocker on every block from Frontinus onward; the handler retroactively
//     rewrites every period delegation's RewardsShares, and the staking
//     keeper's rewards weight queue keeps them up to date afterwards.
//  2. Extra emission: the handler stores a temporary issuance schedule in the
//     mint module, minted on top of the unchanged base mint until the cap is
//     used or the end time passes (see minttypes.ExtraEmission).
//  3. Rewards multipliers: every lock period and every token type earns the
//     same, so locked tokens weigh as much as unlocked ones.
const UpgradeName = netconf.Frontinus

// CubicWeightScale converts the smallest token unit (Gwei, 10^9 per IP)
// to whole IP so the cubed value stays in a sane decimal range.
var CubicWeightScale = math.NewInt(1_000_000_000)

// NewPeriodRewardsMultiplier is the rewards multiplier of every staking
// period. The periods and their durations stay, since existing period
// delegations look them up.
var NewPeriodRewardsMultiplier = math.LegacyOneDec()

// NewLockedTokenMultiplier makes a locked-token validator earn the same as an
// unlocked one of the same size.
var NewLockedTokenMultiplier = math.LegacyOneDec()

// NewUnlockedTokenMultiplier applies to every token type other than the
// locked one.
var NewUnlockedTokenMultiplier = math.LegacyOneDec()

// ExtraEmissionConfig is the per-chain extra emission schedule. The schedule
// starts at the block time of the upgrade height and ends at EndTime, or at
// start + Duration when EndTime is zero (test chains).
type ExtraEmissionConfig struct {
	Cap      math.Int
	EndTime  int64
	Duration int64
}

// PerBlockCeilingSeconds sets the per-block ceiling to the amount the schedule
// releases in this many seconds, so a block mints at most that much extra.
const PerBlockCeilingSeconds = 3

// extraEmissionEndTime is 2028-01-01T00:00:00Z.
const extraEmissionEndTime = 1_830_297_600

var ExtraEmissionByChain = map[string]ExtraEmissionConfig{
	netconf.StoryChainID:    {Cap: dataToGwei(373_189_174), EndTime: extraEmissionEndTime},
	netconf.AeneidChainID:   {Cap: dataToGwei(373_189_174), EndTime: extraEmissionEndTime},
	netconf.LocalChainID:    {Cap: dataToGwei(600_000), Duration: 600},
	netconf.StoryLocalnetID: {Cap: dataToGwei(600_000), Duration: 600},
	netconf.TestChainID:     {Cap: dataToGwei(600_000), Duration: 600},
}

func dataToGwei(amount int64) math.Int {
	return math.NewInt(amount).Mul(math.NewInt(1_000_000_000))
}

var Upgrade = upgrades.Upgrade{
	UpgradeName:          UpgradeName,
	CreateUpgradeHandler: CreateUpgradeHandler,
	StoreUpgrades:        storetypes.StoreUpgrades{},
}

// Fork applies the upgrade at the compiled height. The v1.8.x binary with the
// same height halts there, and nodes switch to this binary at that height. Its
// CometBFT cannot run next to v1.8.x nodes.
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
