package app

import (
	"testing"

	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"

	"github.com/cosmos/cosmos-sdk/testutil"
	"github.com/stretchr/testify/require"

	"github.com/piplabs/story/lib/netconf"
)

// The fork is what runs the v1.9.0 handler at the compiled height. Without the
// fork or its resolver case the height-gated flags would still switch on at H
// while the handler never ran.
func TestFrontinusForkIsRegisteredWithItsHandler(t *testing.T) {
	t.Parallel()

	var fork, upgrade bool
	for _, f := range Forks {
		fork = fork || f.UpgradeName == netconf.Frontinus
	}
	for _, u := range Upgrades {
		upgrade = upgrade || u.UpgradeName == netconf.Frontinus
	}
	require.True(t, fork, "v1.9.0 fork is not registered")
	require.True(t, upgrade, "v1.9.0 handler is not registered")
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
	base := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("t_frontinus")).Ctx.WithLogger(log.NewNopLogger())

	for chainID, height := range want {
		got, ok := GetUpgradeHeight(base.WithChainID(chainID), netconf.Frontinus, 0)
		require.Truef(t, ok, "%s resolved no height", chainID)
		require.Equalf(t, height, got, "%s height", chainID)
	}

	_, ok := GetUpgradeHeight(base.WithChainID("no-such-chain"), netconf.Frontinus, 0)
	require.False(t, ok, "an unknown chain resolved a height")
}
