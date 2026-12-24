package app

// Internal test (package app) so it can call applyRuntimeForkFlags directly.

import (
	"testing"

	storetypes "cosmossdk.io/store/types"

	"github.com/cosmos/cosmos-sdk/runtime"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	distrkeeper "github.com/cosmos/cosmos-sdk/x/distribution/keeper"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	"github.com/stretchr/testify/require"

	"github.com/piplabs/story/client/app/keepers"
	"github.com/piplabs/story/client/app/upgrades/frontinus"
	"github.com/piplabs/story/lib/netconf"
)

// distrAccountKeeper only serves the module address distrkeeper.NewKeeper checks.
type distrAccountKeeper struct {
	distrtypes.AccountKeeper
}

func (distrAccountKeeper) GetModuleAddress(name string) sdk.AccAddress {
	return authtypes.NewModuleAddress(name)
}

func newDistrKeeper(t *testing.T) distrkeeper.Keeper {
	t.Helper()

	return distrkeeper.NewKeeper(moduletestutil.MakeTestEncodingConfig().Codec,
		runtime.NewKVStoreService(storetypes.NewKVStoreKey(distrtypes.StoreKey)),
		distrAccountKeeper{}, nil, nil, authtypes.FeeCollectorName, authtypes.NewModuleAddress("gov").String())
}

// The v1.9.0 runtime flags (cubic weight, zero-safe rewards conversion) must be
// a pure function of (chain id, height): off before the v1.9.0 height, on from
// it, and off on chains that have not registered it.
func TestApplyRuntimeForkFlagsFollowsTheFrontinusHeight(t *testing.T) {
	t.Parallel()

	h, err := netconf.GetUpgradeHeight(netconf.StoryLocalnetID, netconf.Frontinus)
	require.NoError(t, err)

	for _, tc := range []struct {
		name    string
		chainID string
		height  int64
		want    bool
	}{
		{"genesis", netconf.StoryLocalnetID, 0, false},
		{"block before the fork", netconf.StoryLocalnetID, h - 1, false},
		{"fork block", netconf.StoryLocalnetID, h, true},
		{"after the fork", netconf.StoryLocalnetID, h + 1, true},
		{"aeneid, block before the fork", netconf.AeneidChainID, 28_079_999, false},
		{"aeneid, fork block", netconf.AeneidChainID, 28_080_000, true},
		{"mainnet, block before the fork", netconf.StoryChainID, 26_487_999, false},
		{"mainnet, fork block", netconf.StoryChainID, 26_488_000, true},
		{"unknown chain", "unknown-chain", h, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sk := &stakingkeeper.Keeper{}
			dk := newDistrKeeper(t)
			// Start from the opposite value so a no-op cannot pass.
			sk.SetCubicWeightConfig(!tc.want, frontinus.CubicWeightScale)
			dk.SetZeroSafeRewardsConversionEnabled(!tc.want)

			a := &App{Keepers: keepers.Keepers{StakingKeeper: sk, DistrKeeper: dk}}
			a.applyRuntimeForkFlags(sdk.Context{}.WithChainID(tc.chainID).WithBlockHeight(tc.height))

			require.Equal(t, tc.want, sk.IsCubicWeightEnabled())
			require.True(t, frontinus.CubicWeightScale.Equal(sk.GetCubicWeightScale()))
			// The keeper is a value; every copy must see the flag the app set.
			require.Equal(t, tc.want, dk.IsZeroSafeRewardsConversionEnabled())
		})
	}
}
