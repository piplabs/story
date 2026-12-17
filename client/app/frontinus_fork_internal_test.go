package app

import (
	"testing"

	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"

	"github.com/cosmos/cosmos-sdk/testutil"
	"github.com/stretchr/testify/require"

	"github.com/piplabs/story/client/app/upgrades/frontinus"
	"github.com/piplabs/story/lib/netconf"
)

// This line halts at the v1.9.0 height: the fork schedules the plan there and
// no handler exists for it, so x/upgrade stops the node. A handler here would
// let the node run past the height under the old rules.
func TestFrontinusForkHaltsThisLine(t *testing.T) {
	t.Parallel()

	require.Equal(t, netconf.Frontinus, frontinus.UpgradeName)

	var found bool
	for _, fork := range Forks {
		if fork.UpgradeName == netconf.Frontinus {
			found = true
		}
	}
	require.True(t, found, "v1.9.0 fork is not registered")

	for _, upgrade := range Upgrades {
		require.NotEqual(t, netconf.Frontinus, upgrade.UpgradeName, "v1.9.0 must have no handler on this line")
	}
}

func TestFrontinusForkHeights(t *testing.T) {
	t.Parallel()

	want := map[string]int64{
		netconf.AeneidChainID:   28_080_000,
		netconf.StoryChainID:    26_488_000,
		netconf.StoryLocalnetID: 200,
		netconf.LocalChainID:    200,
		netconf.TestChainID:     500,
	}

	key := storetypes.NewKVStoreKey("frontinus")
	base := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("t_frontinus")).Ctx

	for chainID, height := range want {
		ctx := base.WithChainID(chainID).WithLogger(log.NewNopLogger())
		got, ok := GetUpgradeHeight(ctx, netconf.Frontinus, 0)
		require.Truef(t, ok, "%s resolved no height", chainID)
		require.Equalf(t, height, got, "%s height", chainID)
	}

	ctx := base.WithChainID("no-such-chain")
	_, ok := GetUpgradeHeight(ctx, netconf.Frontinus, 0)
	require.False(t, ok, "an unknown chain resolved a height")
}
