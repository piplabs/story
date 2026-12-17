package keeper

// Internal test file (package keeper, not keeper_test) to access private
// methods directly. Tests the deferred MaxValidators reduction flow:
//   applyDeferredMaxValidatorsChange → staking ApplyAndReturnValidatorSetUpdates
//
// Uses the real staking keeper to verify that ABCI validator updates are
// produced correctly.

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttime "github.com/cometbft/cometbft/types/time"

	"github.com/cosmos/cosmos-sdk/codec/address"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	skeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	stypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	authcodec "github.com/cosmos/cosmos-sdk/x/auth/codec"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	frontinusparams "github.com/piplabs/story/client/app/upgrades/frontinus/params"
	"github.com/piplabs/story/client/app/upgrades/seneca"
	estestutil "github.com/piplabs/story/client/x/evmstaking/testutil"
	"github.com/piplabs/story/client/x/evmstaking/types"
	"github.com/piplabs/story/lib/ethclient"
	"github.com/piplabs/story/lib/netconf"
)

var initBech32Once sync.Once

func initBech32Prefixes() {
	cfg := sdk.GetConfig()
	cfg.SetBech32PrefixForAccount("story", "storypub")
	cfg.SetBech32PrefixForValidator("storyvaloper", "storyvaloperpub")
	cfg.SetBech32PrefixForConsensusNode("storyvalcons", "storyvalconspub")
}

func TestDeferredMaxValidatorsChange_EndToEnd(t *testing.T) {
	const numValidators = 25

	initBech32Once.Do(initBech32Prefixes)

	key := storetypes.NewKVStoreKey("test")
	storeService := runtime.NewKVStoreService(key)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient"))
	ctx := testCtx.Ctx.WithBlockHeader(cmtproto.Header{Time: cmttime.Now()}).WithChainID(netconf.TestChainID)

	interfaceRegistry := codectypes.NewInterfaceRegistry()
	cryptocodec.RegisterInterfaces(interfaceRegistry)
	authtypes.RegisterInterfaces(interfaceRegistry)
	banktypes.RegisterInterfaces(interfaceRegistry)
	stypes.RegisterInterfaces(interfaceRegistry)
	cdc := codec.NewProtoCodec(interfaceRegistry)

	ctrl := gomock.NewController(t)
	ak := estestutil.NewMockAccountKeeper(ctrl)
	bk := estestutil.NewMockBankKeeper(ctrl)
	dk := estestutil.NewMockDistributionKeeper(ctrl)
	slk := estestutil.NewMockSlashingKeeper(ctrl)

	ak.EXPECT().AddressCodec().Return(authcodec.NewBech32Codec("story")).AnyTimes()
	ak.EXPECT().GetModuleAddress(gomock.Any()).Return(authtypes.NewModuleAddress(types.ModuleName)).AnyTimes()
	bk.EXPECT().SendCoinsFromModuleToModule(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	sk := skeeper.NewKeeper(cdc, storeService, ak, bk,
		authtypes.NewModuleAddress(stypes.ModuleName).String(),
		address.NewBech32Codec("storyvaloper"),
		address.NewBech32Codec("storyvalcons"))

	params := stypes.NewParams(
		7*24*time.Hour, // unbonding time — long enough
		uint32(numValidators),
		stypes.DefaultMaxEntries,
		stypes.DefaultHistoricalEntries,
		sdk.DefaultBondDenom,
		stypes.DefaultMinCommissionRate,
		math.NewInt(2),
		stypes.DefaultFlexiblePeriodType,
		stypes.DefaultPeriods,
		stypes.DefaultLockedTokenType,
		stypes.DefaultTokenTypes,
		0, // singularity disabled
	)
	require.NoError(t, sk.SetParams(ctx, params))

	ethCl, err := ethclient.NewEngineMock(key)
	require.NoError(t, err)

	esk := NewKeeper(cdc, storeService, ak, bk, slk, sk, dk,
		authtypes.NewModuleAddress(types.ModuleName).String(),
		ethCl,
		address.NewBech32Codec("storyvaloper"))
	require.NoError(t, esk.SetParams(ctx, types.DefaultParams()))

	// Create bonded validators
	for i := 0; i < numValidators; i++ {
		privKey := secp256k1.GenPrivKey()
		pubKey := privKey.PubKey()
		valAddr := sdk.ValAddress(pubKey.Address())
		val, err := stypes.NewValidator(valAddr.String(), pubKey, stypes.Description{Moniker: "test"}, 0)
		require.NoError(t, err)
		val.Commission = stypes.NewCommission(
			math.LegacyNewDecWithPrec(1000, 4),
			math.LegacyNewDecWithPrec(5000, 4),
			math.LegacyNewDecWithPrec(1000, 4),
		)
		valTokens := sk.TokensFromConsensusPower(ctx, 10)
		validator, _, _ := val.AddTokensFromDel(valTokens, math.LegacyNewDecFromInt(valTokens).Quo(math.LegacyNewDec(2)))
		sdkCtx := sdk.UnwrapSDKContext(ctx)
		_ = skeeper.TestingUpdateValidator(sk, sdkCtx, validator, true)
		require.NoError(t, sk.SetValidatorByConsAddr(ctx, validator))
	}

	// Verify pre-state
	bonded, err := sk.GetBondedValidatorsByPower(ctx)
	require.NoError(t, err)
	require.Len(t, bonded, numValidators, "pre: %d validators bonded", numValidators)

	// Step 1: applyDeferredMaxValidatorsChange at Seneca height
	ctx = sdk.UnwrapSDKContext(ctx).WithBlockHeight(300) // TestChainID Seneca = 300
	err = esk.applyDeferredMaxValidatorsChange(ctx)
	require.NoError(t, err)

	p, err := sk.GetParams(ctx)
	require.NoError(t, err)
	require.Equal(t, uint32(21), p.MaxValidators, "MaxValidators should be 21")

	// Step 2: staking ApplyAndReturnValidatorSetUpdates (same as EndBlocker would call)
	updates, err := sk.ApplyAndReturnValidatorSetUpdates(ctx)
	require.NoError(t, err)

	expectedRemovals := numValidators - 21
	require.Len(t, updates, expectedRemovals,
		"Apply should return %d removal updates", expectedRemovals)

	for i, u := range updates {
		require.Equal(t, int64(0), u.Power, "update[%d] should be zero-power", i)
	}

	// Step 3: bonded set is now 21
	bonded, err = sk.GetBondedValidatorsByPower(ctx)
	require.NoError(t, err)
	require.Len(t, bonded, 21, "post: exactly 21 bonded")

	// Step 4: v1.9.0 lowers it again on top of seneca
	ctx = sdk.UnwrapSDKContext(ctx).WithBlockHeight(500) // TestChainID Frontinus = 500
	require.NoError(t, esk.applyDeferredMaxValidatorsChange(ctx))

	p, err = sk.GetParams(ctx)
	require.NoError(t, err)
	require.Equal(t, frontinusparams.NewMaxValidators, p.MaxValidators)

	updates, err = sk.ApplyAndReturnValidatorSetUpdates(ctx)
	require.NoError(t, err)
	require.Len(t, updates, 21-int(frontinusparams.NewMaxValidators))

	bonded, err = sk.GetBondedValidatorsByPower(ctx)
	require.NoError(t, err)
	require.Len(t, bonded, int(frontinusparams.NewMaxValidators))
}

// deferredMaxValidatorsAt returns the first match, so two reductions registered
// at the same height on one chain would silently drop the later one.
func TestDeferredMaxValidatorsHeightsDoNotCollide(t *testing.T) {
	t.Parallel()

	for chainID, upgrades := range netconf.UpgradeHistories {
		senecaHeight, senecaOK := upgrades[netconf.Seneca]
		frontinusHeight, frontinusOK := upgrades[netconf.Frontinus]
		if senecaOK && frontinusOK {
			require.NotEqualf(t, senecaHeight, frontinusHeight, "%s registers seneca and v1.9.0 at the same height", chainID)
		}
	}
}

func TestDeferredMaxValidatorsAt(t *testing.T) {
	t.Parallel()

	tcs := []struct {
		name    string
		chainID string
		height  int64
		want    uint32
		wantOK  bool
	}{
		{"seneca height", netconf.TestChainID, 300, seneca.NewMaxValidators, true},
		{"v1.9.0 height", netconf.TestChainID, 500, frontinusparams.NewMaxValidators, true},
		{"between upgrades", netconf.TestChainID, 350, 0, false},
		{"localnet v1.9.0 height", netconf.StoryLocalnetID, 200, frontinusparams.NewMaxValidators, true},
		{"unknown chain", "unknown-chain", 400, 0, false},
	}

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, ok := deferredMaxValidatorsAt(tc.chainID, tc.height)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestDeferredMaxValidatorsChange_NotUpgradeHeight(t *testing.T) {
	key := storetypes.NewKVStoreKey("test")
	storeService := runtime.NewKVStoreService(key)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient"))
	ctx := testCtx.Ctx.WithBlockHeader(cmtproto.Header{Time: cmttime.Now()}).WithChainID(netconf.TestChainID)

	interfaceRegistry := codectypes.NewInterfaceRegistry()
	cryptocodec.RegisterInterfaces(interfaceRegistry)
	stypes.RegisterInterfaces(interfaceRegistry)
	cdc := codec.NewProtoCodec(interfaceRegistry)

	ctrl := gomock.NewController(t)
	ak := estestutil.NewMockAccountKeeper(ctrl)
	bk := estestutil.NewMockBankKeeper(ctrl)

	ak.EXPECT().AddressCodec().Return(authcodec.NewBech32Codec(sdk.GetConfig().GetBech32AccountAddrPrefix())).AnyTimes()
	ak.EXPECT().GetModuleAddress(gomock.Any()).Return(authtypes.NewModuleAddress(types.ModuleName)).AnyTimes()

	sk := skeeper.NewKeeper(cdc, storeService, ak, bk,
		authtypes.NewModuleAddress(stypes.ModuleName).String(),
		address.NewBech32Codec("storyvaloper"),
		address.NewBech32Codec("storyvalcons"))
	require.NoError(t, sk.SetParams(ctx, stypes.DefaultParams()))

	esk := &Keeper{stakingKeeper: sk}

	origParams, _ := sk.GetParams(ctx)
	origMax := origParams.MaxValidators

	// Height 100 — not Seneca (300)
	ctx = sdk.UnwrapSDKContext(ctx).WithBlockHeight(100)
	err := esk.applyDeferredMaxValidatorsChange(ctx)
	require.NoError(t, err)

	p, _ := sk.GetParams(ctx)
	require.Equal(t, origMax, p.MaxValidators, "should not change at non-upgrade height")
}

func TestDeferredMaxValidatorsChange_AlreadyBelow(t *testing.T) {
	key := storetypes.NewKVStoreKey("test")
	storeService := runtime.NewKVStoreService(key)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient"))
	ctx := testCtx.Ctx.WithBlockHeader(cmtproto.Header{Time: cmttime.Now()}).WithChainID(netconf.TestChainID)

	interfaceRegistry := codectypes.NewInterfaceRegistry()
	cryptocodec.RegisterInterfaces(interfaceRegistry)
	stypes.RegisterInterfaces(interfaceRegistry)
	cdc := codec.NewProtoCodec(interfaceRegistry)

	ctrl := gomock.NewController(t)
	ak := estestutil.NewMockAccountKeeper(ctrl)
	bk := estestutil.NewMockBankKeeper(ctrl)

	ak.EXPECT().AddressCodec().Return(authcodec.NewBech32Codec(sdk.GetConfig().GetBech32AccountAddrPrefix())).AnyTimes()
	ak.EXPECT().GetModuleAddress(gomock.Any()).Return(authtypes.NewModuleAddress(types.ModuleName)).AnyTimes()

	sk := skeeper.NewKeeper(cdc, storeService, ak, bk,
		authtypes.NewModuleAddress(stypes.ModuleName).String(),
		address.NewBech32Codec("storyvaloper"),
		address.NewBech32Codec("storyvalcons"))

	params := stypes.DefaultParams()
	params.MaxValidators = 10
	require.NoError(t, sk.SetParams(ctx, params))

	esk := &Keeper{stakingKeeper: sk}

	ctx = sdk.UnwrapSDKContext(ctx).WithBlockHeight(300)
	err := esk.applyDeferredMaxValidatorsChange(ctx)
	require.NoError(t, err)

	p, _ := sk.GetParams(ctx)
	require.Equal(t, uint32(10), p.MaxValidators, "should not increase")
}

// Chain that has not registered Seneca in UpgradeHistories must no-op without
// touching staking params.
func TestDeferredMaxValidatorsChange_SenecaNotRegistered(t *testing.T) {
	key := storetypes.NewKVStoreKey("test")
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient"))
	// "unknown-chain" is not in netconf.UpgradeHistories.
	ctx := testCtx.Ctx.WithBlockHeader(cmtproto.Header{Time: cmttime.Now()}).WithChainID("unknown-chain")

	ctrl := gomock.NewController(t)
	mockSK := estestutil.NewMockStakingKeeper(ctrl)
	// No EXPECT() calls — Get/SetParams must not be invoked when Seneca is
	// not registered (the function should short-circuit).

	esk := &Keeper{stakingKeeper: mockSK}

	ctx = sdk.UnwrapSDKContext(ctx).WithBlockHeight(300)
	require.NoError(t, esk.applyDeferredMaxValidatorsChange(ctx))
}

// GetParams failure must surface as a wrapped error.
func TestDeferredMaxValidatorsChange_GetParamsError(t *testing.T) {
	key := storetypes.NewKVStoreKey("test")
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient"))
	ctx := testCtx.Ctx.WithBlockHeader(cmtproto.Header{Time: cmttime.Now()}).WithChainID(netconf.TestChainID)

	ctrl := gomock.NewController(t)
	mockSK := estestutil.NewMockStakingKeeper(ctrl)
	sentinel := errors.New("boom-get")
	mockSK.EXPECT().GetParams(gomock.Any()).Return(stypes.Params{}, sentinel)

	esk := &Keeper{stakingKeeper: mockSK}

	ctx = sdk.UnwrapSDKContext(ctx).WithBlockHeight(300) // TestChainID Seneca = 300
	err := esk.applyDeferredMaxValidatorsChange(ctx)
	require.Error(t, err)
	require.ErrorIs(t, err, sentinel)
}

// EndBlock must propagate (wrapped) errors from applyDeferredMaxValidatorsChange
// and short-circuit before invoking the singularity / staking EndBlocker path.
func TestEndBlock_DeferredMaxValidatorsErrorWrapped(t *testing.T) {
	key := storetypes.NewKVStoreKey("test")
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient"))
	ctx := testCtx.Ctx.WithBlockHeader(cmtproto.Header{Time: cmttime.Now()}).WithChainID(netconf.TestChainID)

	ctrl := gomock.NewController(t)
	mockSK := estestutil.NewMockStakingKeeper(ctrl)
	sentinel := errors.New("boom-endblock")
	// At Seneca height, applyDeferredMaxValidatorsChange reaches GetParams.
	// Returning an error here forces EndBlock's error-wrap path; no other
	// staking calls should be invoked because EndBlock short-circuits.
	mockSK.EXPECT().GetParams(gomock.Any()).Return(stypes.Params{}, sentinel)

	esk := &Keeper{stakingKeeper: mockSK}

	ctx = sdk.UnwrapSDKContext(ctx).WithBlockHeight(300) // TestChainID Seneca = 300
	updates, err := esk.EndBlock(ctx)
	require.Nil(t, updates)
	require.Error(t, err)
	require.ErrorIs(t, err, sentinel)
	require.Contains(t, err.Error(), "apply deferred max validators change")
}

// SetParams failure must surface as a wrapped error.
func TestDeferredMaxValidatorsChange_SetParamsError(t *testing.T) {
	key := storetypes.NewKVStoreKey("test")
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient"))
	ctx := testCtx.Ctx.WithBlockHeader(cmtproto.Header{Time: cmttime.Now()}).WithChainID(netconf.TestChainID)

	ctrl := gomock.NewController(t)
	mockSK := estestutil.NewMockStakingKeeper(ctrl)
	params := stypes.DefaultParams()
	params.MaxValidators = 80 // must exceed seneca.NewMaxValidators (21) so SetParams is reached
	sentinel := errors.New("boom-set")
	mockSK.EXPECT().GetParams(gomock.Any()).Return(params, nil)
	mockSK.EXPECT().SetParams(gomock.Any(), gomock.Any()).Return(sentinel)

	esk := &Keeper{stakingKeeper: mockSK}

	ctx = sdk.UnwrapSDKContext(ctx).WithBlockHeight(300)
	err := esk.applyDeferredMaxValidatorsChange(ctx)
	require.Error(t, err)
	require.ErrorIs(t, err, sentinel)
}
