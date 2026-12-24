package frontinus

import (
	"context"
	"errors"
	"math/rand"
	"testing"
	"time"

	"cosmossdk.io/core/address"
	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"

	addresscodec "github.com/cosmos/cosmos-sdk/codec/address"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	distrkeeper "github.com/cosmos/cosmos-sdk/x/distribution/keeper"
	dtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	stypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	frontinus_mocks "github.com/piplabs/story/client/app/upgrades/frontinus/testutil"
	minttypes "github.com/piplabs/story/client/x/mint/types"
	"github.com/piplabs/story/lib/netconf"
)

// ---------------------------------------------------------------------------
// Extra emission schedule
// ---------------------------------------------------------------------------

// testBlockTime is the block time of the upgrade block in testCtx
// (2026-12-15T00:00:00Z).
var testBlockTime = time.Unix(1_797_292_800, 0).UTC()

var mintParamsFixture = minttypes.Params{
	MintDenom:         "stake",
	InflationsPerYear: math.LegacyMustNewDecFromStr("15315000000000000"),
	BlocksPerYear:     13_140_000,
}

// Every chain with a Frontinus entry needs a schedule, or the handler aborts.
func TestExtraEmissionByChain_AllFrontinusChainsCovered(t *testing.T) {
	for chainID, upgrades := range netconf.UpgradeHistories {
		if _, ok := upgrades[netconf.Frontinus]; !ok {
			continue
		}
		_, ok := ExtraEmissionByChain[chainID]
		require.True(t, ok, "chain %q has Frontinus but no ExtraEmissionByChain entry", chainID)
	}
}

func TestExtraEmissionByChain_Values(t *testing.T) {
	end := time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	wantCap := math.NewInt(373_189_174).Mul(math.NewInt(1_000_000_000))
	for _, chainID := range []string{netconf.StoryChainID, netconf.AeneidChainID} {
		cfg := ExtraEmissionByChain[chainID]
		require.True(t, wantCap.Equal(cfg.Cap), "chain %q cap %s", chainID, cfg.Cap)
		require.Equal(t, end, cfg.EndTime, "chain %q end time", chainID)
		require.Zero(t, cfg.Duration, "chain %q duration", chainID)
	}
	for chainID, cfg := range ExtraEmissionByChain {
		require.True(t, cfg.Cap.IsPositive(), "chain %q cap", chainID)
		require.True(t, cfg.EndTime > 0 || cfg.Duration > 0, "chain %q has no end", chainID)
	}
}

func TestNewExtraEmission(t *testing.T) {
	t.Run("absolute end time", func(t *testing.T) {
		ctx := testCtx(t, netconf.StoryChainID, 500)
		e, err := newExtraEmission(ctx)
		require.NoError(t, err)
		require.NoError(t, e.Validate())
		require.Equal(t, testBlockTime.Unix(), e.StartTime)
		require.Equal(t, int64(extraEmissionEndTime), e.EndTime)
		require.True(t, e.Minted.IsZero())
		require.Equal(t, e.StartTime, e.LastBlockTime)

		// The ceiling is the 3-second release, rounded up.
		duration := math.NewInt(e.EndTime - e.StartTime)
		floor := e.Cap.MulRaw(PerBlockCeilingSeconds).Quo(duration)
		require.True(t, e.PerBlockCeiling.Equal(floor.AddRaw(1)), "ceiling %s floor %s", e.PerBlockCeiling, floor)
		// About 11.3 DATA per second over the 382 days to 2028.
		require.True(t, e.PerBlockCeiling.GT(math.NewInt(33_000_000_000)) &&
			e.PerBlockCeiling.LT(math.NewInt(34_000_000_000)), "ceiling %s", e.PerBlockCeiling)
	})

	t.Run("relative duration", func(t *testing.T) {
		ctx := testCtx(t, netconf.TestChainID, 500)
		e, err := newExtraEmission(ctx)
		require.NoError(t, err)
		require.Equal(t, testBlockTime.Unix()+600, e.EndTime)
		// 600,000 DATA over 600 s, 3 s per block: exactly 3,000 DATA.
		require.True(t, e.PerBlockCeiling.Equal(math.NewInt(3_000).Mul(math.NewInt(1_000_000_000))))
	})

	t.Run("unknown chain", func(t *testing.T) {
		_, err := newExtraEmission(testCtx(t, "unknown-chain", 500))
		require.ErrorContains(t, err, "no extra emission registered")
	})

	t.Run("upgrade after the end time", func(t *testing.T) {
		ctx := testCtx(t, netconf.StoryChainID, 500).WithBlockTime(time.Unix(extraEmissionEndTime, 0))
		_, err := newExtraEmission(ctx)
		require.ErrorContains(t, err, "end time is not after")
	})
}

// ---------------------------------------------------------------------------
// runFrontinusUpgrade — integration tests against mock keepers
// ---------------------------------------------------------------------------

// stakingParamsFixture is the mainnet shape before the fork: four periods with
// lock bonuses and the locked token type at 0.025.
func stakingParamsFixture() stypes.Params {
	p := stypes.DefaultParams()
	p.LockedTokenType = 0
	p.TokenTypes = []stypes.TokenTypeInfo{
		{TokenType: 0, RewardsMultiplier: math.LegacyMustNewDecFromStr("0.025")},
		{TokenType: 1, RewardsMultiplier: math.LegacyOneDec()},
	}
	p.Periods = []stypes.Period{
		{PeriodType: 0, Duration: 0, RewardsMultiplier: math.LegacyOneDec()},
		{PeriodType: 1, Duration: 90 * 24 * time.Hour, RewardsMultiplier: math.LegacyMustNewDecFromStr("1.051")},
		{PeriodType: 2, Duration: 360 * 24 * time.Hour, RewardsMultiplier: math.LegacyMustNewDecFromStr("1.16")},
		{PeriodType: 3, Duration: 540 * 24 * time.Hour, RewardsMultiplier: math.LegacyMustNewDecFromStr("1.34")},
	}

	return p
}

// upgradedStakingParams is stakingParamsFixture with the new multipliers.
func upgradedStakingParams() stypes.Params {
	p := stakingParamsFixture()
	p.TokenTypes[0].RewardsMultiplier = math.LegacyOneDec()
	for i := range p.Periods {
		p.Periods[i].RewardsMultiplier = math.LegacyOneDec()
	}

	return p
}

// paramsStore backs GetParams / SetParams on sk with an in-memory copy of
// params and returns it, so a test can read what the handler stored.
func paramsStore(sk *frontinus_mocks.MockStakingKeeper, params stypes.Params) *stypes.Params {
	cur := params
	sk.EXPECT().GetParams(gomock.Any()).DoAndReturn(
		func(context.Context) (stypes.Params, error) { return cur, nil },
	).AnyTimes()
	sk.EXPECT().SetParams(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p stypes.Params) error { cur = p; return nil },
	).AnyTimes()

	return &cur
}

// testCtx returns an sdk.Context backed by an in-memory store and wired to
// chainID + height. The store presence avoids nil-pointer panics in log
// helpers that call ctx.Value(...).
func testCtx(t *testing.T, chainID string, height int64) sdk.Context {
	t.Helper()
	key := storetypes.NewKVStoreKey("test")
	tkey := storetypes.NewTransientStoreKey("test_transient")
	return testutil.DefaultContextWithDB(t, key, tkey).Ctx.
		WithChainID(chainID).
		WithBlockHeight(height).
		WithBlockTime(testBlockTime)
}

// TestRunFrontinusUpgrade_HappyPath_NoValidators is the minimal end-to-end test
// against a chain with zero validators. Each step is reached:
// withdrawAllRewards / recalculateCubicWeights (no-op loops),
// scheduleExtraEmission (real work), verifyUpgrade (mint checks). Confirms wiring + error
// propagation without combinatorial mock setup.
func TestRunFrontinusUpgrade_HappyPath_NoValidators(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	sk := frontinus_mocks.NewMockStakingKeeper(ctrl)
	dk := frontinus_mocks.NewMockDistributionKeeper(ctrl)
	mk := frontinus_mocks.NewMockMintKeeper(ctrl)

	// TestChainID has Frontinus=500. verifyUpgrade's chain-ID + height guard
	// requires ctx.BlockHeight() == Frontinus.
	ctx := testCtx(t, netconf.TestChainID, 500)

	stakingParams := paramsStore(sk, stakingParamsFixture())

	// Step 1 + Step 2 each pull GetAllValidators once.
	sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{}, nil).Times(2)
	// Step 1 reads and writes the fee pool even with no validators.
	dk.EXPECT().GetFeePool(gomock.Any()).Return(dtypes.InitialFeePool(), nil)
	dk.EXPECT().SetFeePool(gomock.Any(), gomock.Any()).Return(nil)

	// Step 3: read mint params (never written), store the schedule.
	mk.EXPECT().GetParams(gomock.Any()).Return(mintParamsFixture, nil)
	var stored minttypes.ExtraEmission
	mk.EXPECT().SetExtraEmission(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ interface{}, e minttypes.ExtraEmission) error {
			stored = e
			return nil
		},
	)

	// Step 4: re-read validators (empty), staking params, mint state.
	sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{}, nil)
	mk.EXPECT().GetParams(gomock.Any()).Return(mintParamsFixture, nil)
	mk.EXPECT().GetExtraEmission(gomock.Any()).DoAndReturn(
		func(_ interface{}) (minttypes.ExtraEmission, bool, error) { return stored, true, nil },
	)

	require.NoError(t, runFrontinusUpgrade(ctx, sk, dk, mk))
	want := upgradedStakingParams()
	require.True(t, want.Equal(stakingParams), "staking params %v", stakingParams)

	expected, err := newExtraEmission(ctx)
	require.NoError(t, err)
	require.Equal(t, expected, stored)
}

// TestRunFrontinusUpgrade_MintGetParamsFails: error propagation from Step 3.
func TestRunFrontinusUpgrade_MintGetParamsFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	sk := frontinus_mocks.NewMockStakingKeeper(ctrl)
	dk := frontinus_mocks.NewMockDistributionKeeper(ctrl)
	mk := frontinus_mocks.NewMockMintKeeper(ctrl)

	paramsStore(sk, stakingParamsFixture())
	sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{}, nil).Times(2)
	dk.EXPECT().GetFeePool(gomock.Any()).Return(dtypes.InitialFeePool(), nil)
	dk.EXPECT().SetFeePool(gomock.Any(), gomock.Any()).Return(nil)
	mk.EXPECT().GetParams(gomock.Any()).Return(minttypes.Params{}, assertErr("boom"))

	err := runFrontinusUpgrade(testCtx(t, netconf.TestChainID, 500), sk, dk, mk)
	require.ErrorContains(t, err, "get mint params")
}

// TestRunFrontinusUpgrade_StakingGetParamsFails: error propagation from Step 2.
func TestRunFrontinusUpgrade_StakingGetParamsFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	sk := frontinus_mocks.NewMockStakingKeeper(ctrl)
	dk := frontinus_mocks.NewMockDistributionKeeper(ctrl)
	mk := frontinus_mocks.NewMockMintKeeper(ctrl)

	sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{}, nil)
	dk.EXPECT().GetFeePool(gomock.Any()).Return(dtypes.InitialFeePool(), nil)
	dk.EXPECT().SetFeePool(gomock.Any(), gomock.Any()).Return(nil)
	sk.EXPECT().GetParams(gomock.Any()).Return(stypes.Params{}, assertErr("staking params boom"))

	ctx := testCtx(t, netconf.TestChainID, 500)
	err := runFrontinusUpgrade(ctx, sk, dk, mk)
	require.Error(t, err)
	require.ErrorContains(t, err, "update rewards multipliers: get staking params")
}

// TestRunFrontinusUpgrade_HappyPath_OneValidator drives the handler through a
// realistic single-validator / single-delegation / single-period-delegation
// state. Exercises the inner loops of withdrawAllRewards, recalculateCubicWeights,
// and verifyUpgrade that the no-validators test cannot reach.
//
// Setup:
//   - 1 validator with 10 IP staked, SupportTokenType=1 (unlocked, mult 1.0)
//   - 1 delegator with the full 10 IP, period_type=3 (mult 1.34 before the fork)
//   - 1 period delegation of 10 IP
//
// Expected post-upgrade values (cubic recalc with the new multipliers):
//
//	pdTokens = 10 IP = 10 × 10^9 Gwei = 10^10 stake units
//	bondIP   = 10^10 / CubicWeightScale(10^9) = 10
//	cubic    = 10^3 × 1.0 × 1.0 = 1000 (the 540-day lock no longer adds 1.34)
//	⇒ pd.RewardsShares = del.RewardsShares = val.RewardsTokens = val.DelegatorRewardsShares = 1000
func TestRunFrontinusUpgrade_HappyPath_OneValidator(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	sk := frontinus_mocks.NewMockStakingKeeper(ctrl)
	dk := frontinus_mocks.NewMockDistributionKeeper(ctrl)
	mk := frontinus_mocks.NewMockMintKeeper(ctrl)

	// Address fixtures (bech32 — must round-trip through sdk.{Acc,Val}AddressFromBech32).
	delAddrBytes := make([]byte, 20)
	delAddrBytes[0] = 1
	delAddr := sdk.AccAddress(delAddrBytes)
	valAddrBytes := make([]byte, 20)
	valAddrBytes[0] = 2
	valAddr := sdk.ValAddress(valAddrBytes)

	tenIPGwei := math.NewInt(10_000_000_000) // 10 IP in Gwei
	tenIPDec := math.LegacyNewDecFromInt(tenIPGwei)

	// Pre-upgrade validator state (linear rewards).
	preVal := stypes.Validator{
		OperatorAddress:        valAddr.String(),
		Tokens:                 tenIPGwei,
		DelegatorShares:        tenIPDec,
		SupportTokenType:       1,
		RewardsTokens:          tenIPDec, // linear pre-Frontinus
		DelegatorRewardsShares: tenIPDec,
	}
	preDel := stypes.Delegation{
		DelegatorAddress: delAddr.String(),
		ValidatorAddress: valAddr.String(),
		Shares:           tenIPDec,
		RewardsShares:    tenIPDec,
	}
	prePD := stypes.PeriodDelegation{
		DelegatorAddress:   delAddr.String(),
		ValidatorAddress:   valAddr.String(),
		PeriodDelegationId: "1",
		PeriodType:         3,
		Shares:             tenIPDec,
		RewardsShares:      tenIPDec,
	}

	// Expected post-upgrade values.
	const expectedCubic = 1000 // (10)^3 × 1.0 × 1.0
	expectedCubicDec := math.LegacyNewDec(expectedCubic)

	stakingParams := paramsStore(sk, stakingParamsFixture())

	// ---- Step 1: withdrawAllRewards ----
	sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{preVal}, nil)
	dk.EXPECT().WithdrawValidatorCommission(gomock.Any(), gomock.Any()).Return(sdk.Coins{}, nil)
	sk.EXPECT().GetValidatorDelegations(gomock.Any(), gomock.Any()).Return([]stypes.Delegation{preDel}, nil)
	dk.EXPECT().WithdrawDelegationRewards(gomock.Any(), gomock.Any(), gomock.Any()).Return(sdk.Coins{}, nil)
	// Second loop: move the residue to the UBI pool, then zero it.
	residue := sdk.DecCoins{sdk.NewDecCoinFromDec("stake", math.LegacyMustNewDecFromStr("12.919539463871905363"))}
	initialUbi := sdk.DecCoins{sdk.NewDecCoinFromDec("stake", math.LegacyMustNewDecFromStr("5.5"))}
	dk.EXPECT().GetFeePool(gomock.Any()).Return(dtypes.FeePool{Ubi: initialUbi}, nil)
	dk.EXPECT().GetValidatorOutstandingRewards(gomock.Any(), valAddr).
		Return(dtypes.ValidatorOutstandingRewards{Rewards: residue}, nil)
	dk.EXPECT().GetValidatorCurrentRewards(gomock.Any(), valAddr).
		Return(dtypes.ValidatorCurrentRewards{Rewards: residue, Period: 7}, nil)
	var clearedCurrent dtypes.ValidatorCurrentRewards
	dk.EXPECT().SetValidatorCurrentRewards(gomock.Any(), valAddr, gomock.Any()).
		DoAndReturn(func(_ interface{}, _ sdk.ValAddress, c dtypes.ValidatorCurrentRewards) error {
			clearedCurrent = c
			return nil
		})
	dk.EXPECT().SetValidatorOutstandingRewards(gomock.Any(), valAddr, dtypes.ValidatorOutstandingRewards{}).Return(nil)
	dk.EXPECT().SetValidatorAccumulatedCommission(gomock.Any(), valAddr, dtypes.ValidatorAccumulatedCommission{}).Return(nil)
	var storedFeePool dtypes.FeePool
	dk.EXPECT().SetFeePool(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ interface{}, fp dtypes.FeePool) error {
			storedFeePool = fp
			return nil
		})

	// ---- Step 2: updateRewardsMultipliers (paramsStore), recalculateCubicWeights ----
	sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{preVal}, nil)
	sk.EXPECT().GetValidatorDelegations(gomock.Any(), gomock.Any()).Return([]stypes.Delegation{preDel}, nil).Times(2)
	sk.EXPECT().GetAllPeriodDelegationsByDelAndValAddr(gomock.Any(), gomock.Any(), gomock.Any()).
		Return([]stypes.PeriodDelegation{prePD}, nil).Times(2)
	// Capture mutated PD / del / val so Step 4 can read them back.
	var postPD stypes.PeriodDelegation
	sk.EXPECT().SetPeriodDelegation(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ interface{}, _ sdk.AccAddress, _ sdk.ValAddress, pd stypes.PeriodDelegation) error {
			postPD = pd
			return nil
		})
	var postDel stypes.Delegation
	sk.EXPECT().SetDelegation(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ interface{}, d stypes.Delegation) error {
			postDel = d
			return nil
		})
	dk.EXPECT().GetDelegatorStartingInfo(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(dtypes.DelegatorStartingInfo{RewardsStake: tenIPDec}, nil)
	var postStartingInfo dtypes.DelegatorStartingInfo
	dk.EXPECT().SetDelegatorStartingInfo(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ interface{}, _ sdk.ValAddress, _ sdk.AccAddress, info dtypes.DelegatorStartingInfo) error {
			postStartingInfo = info
			return nil
		})
	var postVal stypes.Validator
	sk.EXPECT().SetValidator(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ interface{}, v stypes.Validator) error {
			postVal = v
			return nil
		})

	// ---- Step 3: scheduleExtraEmission ----
	mk.EXPECT().GetParams(gomock.Any()).Return(mintParamsFixture, nil)
	var storedSchedule minttypes.ExtraEmission
	mk.EXPECT().SetExtraEmission(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ interface{}, e minttypes.ExtraEmission) error {
			storedSchedule = e
			return nil
		},
	)

	// ---- Step 4: verifyUpgrade ----
	sk.EXPECT().GetAllValidators(gomock.Any()).DoAndReturn(
		func(_ interface{}) ([]stypes.Validator, error) { return []stypes.Validator{postVal}, nil },
	)
	dk.EXPECT().GetValidatorOutstandingRewards(gomock.Any(), gomock.Any()).
		Return(dtypes.ValidatorOutstandingRewards{}, nil)
	dk.EXPECT().GetValidatorAccumulatedCommission(gomock.Any(), gomock.Any()).
		Return(dtypes.ValidatorAccumulatedCommission{}, nil)
	sk.EXPECT().GetValidatorDelegations(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ interface{}, _ sdk.ValAddress) ([]stypes.Delegation, error) {
			return []stypes.Delegation{postDel}, nil
		},
	).Times(2)
	sk.EXPECT().GetAllPeriodDelegationsByDelAndValAddr(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ interface{}, _ sdk.AccAddress, _ sdk.ValAddress) ([]stypes.PeriodDelegation, error) {
			return []stypes.PeriodDelegation{postPD}, nil
		},
	).Times(2)
	dk.EXPECT().GetDelegatorStartingInfo(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ interface{}, _ sdk.ValAddress, _ sdk.AccAddress) (dtypes.DelegatorStartingInfo, error) {
			return postStartingInfo, nil
		},
	)
	mk.EXPECT().GetParams(gomock.Any()).Return(mintParamsFixture, nil)
	mk.EXPECT().GetExtraEmission(gomock.Any()).DoAndReturn(
		func(_ interface{}) (minttypes.ExtraEmission, bool, error) { return storedSchedule, true, nil },
	)

	// ---- Drive the handler ----
	ctx := testCtx(t, netconf.TestChainID, 500)
	require.NoError(t, runFrontinusUpgrade(ctx, sk, dk, mk))

	want := upgradedStakingParams()
	require.True(t, want.Equal(stakingParams), "staking params %v", stakingParams)

	// ---- Assert cubic recalc results ----
	require.True(t, expectedCubicDec.Equal(postPD.RewardsShares),
		"pd.RewardsShares mismatch: expected %s, got %s", expectedCubicDec, postPD.RewardsShares)
	require.True(t, expectedCubicDec.Equal(postDel.RewardsShares),
		"del.RewardsShares mismatch: expected %s, got %s", expectedCubicDec, postDel.RewardsShares)
	require.True(t, expectedCubicDec.Equal(postVal.RewardsTokens),
		"val.RewardsTokens mismatch: expected %s, got %s", expectedCubicDec, postVal.RewardsTokens)
	require.True(t, expectedCubicDec.Equal(postVal.DelegatorRewardsShares),
		"val.DelegatorRewardsShares mismatch: expected %s, got %s", expectedCubicDec, postVal.DelegatorRewardsShares)
	require.True(t, expectedCubicDec.Equal(postStartingInfo.RewardsStake),
		"startingInfo.RewardsStake mismatch: expected %s, got %s", expectedCubicDec, postStartingInfo.RewardsStake)

	// The delegation starts at H-1 so a withdrawal in block H still pays block H.
	require.Equal(t, uint64(499), postStartingInfo.Height)

	// The outstanding residue is moved to the UBI pool, once (the commission
	// and current rewards it contains are not added again), and the current
	// period keeps its number but no rewards.
	require.Equal(t, initialUbi.Add(residue...).String(), storedFeePool.Ubi.String())
	require.True(t, clearedCurrent.Rewards.IsZero())
	require.Equal(t, uint64(7), clearedCurrent.Period)
}

// ---------------------------------------------------------------------------
// scheduleExtraEmission — direct unit tests for error paths
// ---------------------------------------------------------------------------

func TestScheduleExtraEmission_UnknownChain(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mk := frontinus_mocks.NewMockMintKeeper(ctrl)

	ctx := testCtx(t, "unknown-chain", 500)
	require.ErrorContains(t, scheduleExtraEmission(ctx, mk), "no extra emission registered")
}

func TestScheduleExtraEmission_SetFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mk := frontinus_mocks.NewMockMintKeeper(ctrl)
	mk.EXPECT().SetExtraEmission(gomock.Any(), gomock.Any()).Return(assertErr("set boom"))

	ctx := testCtx(t, netconf.TestChainID, 500)
	require.ErrorContains(t, scheduleExtraEmission(ctx, mk), "set extra emission")
}

// ---------------------------------------------------------------------------
// verifyUpgrade — chain-ID guard exercised independently of the full handler
// ---------------------------------------------------------------------------

func TestVerifyUpgrade_RejectsWrongHeight(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	sk := frontinus_mocks.NewMockStakingKeeper(ctrl)
	dk := frontinus_mocks.NewMockDistributionKeeper(ctrl)
	mk := frontinus_mocks.NewMockMintKeeper(ctrl)

	// TestChainID has Frontinus=500. Run verifyUpgrade at height 499 — should fail
	// the chain-ID + height invariant BEFORE any keeper call.
	ctx := testCtx(t, netconf.TestChainID, 499)
	err := verifyUpgrade(ctx, sk, dk, mk, mintParamsFixture)
	require.Error(t, err)
	require.ErrorContains(t, err, "unexpected height")
}

func TestVerifyUpgrade_RejectsMissingFrontinus(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	sk := frontinus_mocks.NewMockStakingKeeper(ctrl)
	dk := frontinus_mocks.NewMockDistributionKeeper(ctrl)
	mk := frontinus_mocks.NewMockMintKeeper(ctrl)

	ctx := testCtx(t, "no-such-chain", 500)
	err := verifyUpgrade(ctx, sk, dk, mk, mintParamsFixture)
	require.Error(t, err)
}

// ---------------------------------------------------------------------------
// addressRewardsShares — pure-function math
// ---------------------------------------------------------------------------

func TestCubicRewardsShares_ScaleAndCube(t *testing.T) {
	scale := math.LegacyNewDecFromInt(CubicWeightScale) // 10^9
	tt := math.LegacyOneDec()
	pp := math.LegacyOneDec()

	// 1 IP = 10^9 Gwei → bondIP = 1 → cubic = 1
	rs := addressRewardsShares(math.NewInt(1_000_000_000), math.NewInt(1_000_000_000), scale, tt, pp)
	require.True(t, math.LegacyOneDec().Equal(rs))

	// 10 IP → cubic = 1000
	rs = addressRewardsShares(math.NewInt(10_000_000_000), math.NewInt(10_000_000_000), scale, tt, pp)
	require.True(t, math.LegacyNewDec(1000).Equal(rs))

	// Apply token/period multipliers: 10 IP × 0.5 × 1.0 = 500
	tt = math.LegacyMustNewDecFromStr("0.5")
	rs = addressRewardsShares(math.NewInt(10_000_000_000), math.NewInt(10_000_000_000), scale, tt, pp)
	require.True(t, math.LegacyNewDec(500).Equal(rs))
}

// A locked stake weighs the same as an unlocked one of the same size: the cube
// of the stake in IP.
func TestCubicRewardsShares_LockedMultiplier(t *testing.T) {
	scale := math.LegacyNewDecFromInt(CubicWeightScale)
	require.True(t, NewLockedTokenMultiplier.Equal(math.LegacyOneDec()))
	locked, one := NewLockedTokenMultiplier, NewPeriodRewardsMultiplier
	for _, tc := range []struct {
		gwei int64
		want string
	}{
		{10_000_000_000, "1000.000000000000000000"},                               // 10 IP
		{1_024_000_000_000, "1073741824.000000000000000000"},                      // 1024 IP: 1024^3
		{1_000_000_000_000_000, "1000000000000000000.000000000000000000"},         // 1M IP
		{1_500_000_000, "3.375000000000000000"},                                   // 1.5 IP
		{100_000_000_000_000_000, "1000000000000000000000000.000000000000000000"}, // 100M IP: no overflow
	} {
		got := addressRewardsShares(math.NewInt(tc.gwei), math.NewInt(tc.gwei), scale, locked, one)
		require.Equal(t, tc.want, got.String(), "gwei %d", tc.gwei)
		unlocked := addressRewardsShares(math.NewInt(tc.gwei), math.NewInt(tc.gwei), scale, NewUnlockedTokenMultiplier, one)
		require.True(t, unlocked.Equal(got), "gwei %d", tc.gwei)
	}
}

// ---------------------------------------------------------------------------
// updateRewardsMultipliers / withNewRewardsMultipliers / checkRewardsMultipliers
// ---------------------------------------------------------------------------

func TestWithNewRewardsMultipliers(t *testing.T) {
	in := stakingParamsFixture()
	out, err := withNewRewardsMultipliers(in)
	require.NoError(t, err)

	want := upgradedStakingParams()
	require.True(t, want.Equal(&out), "got %v", out)
	require.NoError(t, out.Validate(), "x/staking must accept the new multipliers")
	require.NoError(t, checkRewardsMultipliers(out))
	require.Equal(t, "1.000000000000000000", out.TokenTypes[0].RewardsMultiplier.String())

	// The input keeps its multipliers: the slices are copied, not aliased.
	orig := stakingParamsFixture()
	require.True(t, orig.Equal(&in), "input modified: %v", in)

	// The locked type is found by LockedTokenType, not by position.
	in = stakingParamsFixture()
	in.LockedTokenType = 1
	out, err = withNewRewardsMultipliers(in)
	require.NoError(t, err)
	require.True(t, out.TokenTypes[0].RewardsMultiplier.Equal(NewUnlockedTokenMultiplier))
	require.True(t, out.TokenTypes[1].RewardsMultiplier.Equal(NewLockedTokenMultiplier))
}

func TestWithNewRewardsMultipliers_Errors(t *testing.T) {
	p := stakingParamsFixture()
	p.LockedTokenType = 7
	_, err := withNewRewardsMultipliers(p)
	require.ErrorContains(t, err, "locked token type not found")

	p = stakingParamsFixture()
	p.Periods = nil
	_, err = withNewRewardsMultipliers(p)
	require.ErrorContains(t, err, "no periods")
}

func TestCheckRewardsMultipliers(t *testing.T) {
	require.NoError(t, checkRewardsMultipliers(upgradedStakingParams()))
	require.ErrorContains(t, checkRewardsMultipliers(stakingParamsFixture()), "period rewards multiplier not updated")

	p := upgradedStakingParams()
	p.TokenTypes[0].RewardsMultiplier = math.LegacyMustNewDecFromStr("0.000000000000000002")
	require.ErrorContains(t, checkRewardsMultipliers(p), "token type rewards multiplier not updated")
}

func TestUpdateRewardsMultipliers_Errors(t *testing.T) {
	ctx := testCtx(t, netconf.TestChainID, 500)
	newSK := func(t *testing.T) *frontinus_mocks.MockStakingKeeper {
		t.Helper()
		return frontinus_mocks.NewMockStakingKeeper(gomock.NewController(t))
	}

	t.Run("get fails", func(t *testing.T) {
		sk := newSK(t)
		sk.EXPECT().GetParams(gomock.Any()).Return(stypes.Params{}, assertErr("boom"))
		_, err := updateRewardsMultipliers(ctx, sk)
		require.ErrorContains(t, err, "get staking params")
	})
	t.Run("locked type missing", func(t *testing.T) {
		sk := newSK(t)
		p := stakingParamsFixture()
		p.LockedTokenType = 7
		sk.EXPECT().GetParams(gomock.Any()).Return(p, nil)
		_, err := updateRewardsMultipliers(ctx, sk)
		require.ErrorContains(t, err, "locked token type not found")
	})
	t.Run("set fails", func(t *testing.T) {
		sk := newSK(t)
		sk.EXPECT().GetParams(gomock.Any()).Return(stakingParamsFixture(), nil)
		sk.EXPECT().SetParams(gomock.Any(), gomock.Any()).Return(assertErr("boom"))
		_, err := updateRewardsMultipliers(ctx, sk)
		require.ErrorContains(t, err, "set staking params")
	})
	t.Run("reload fails", func(t *testing.T) {
		sk := newSK(t)
		sk.EXPECT().GetParams(gomock.Any()).Return(stakingParamsFixture(), nil)
		sk.EXPECT().SetParams(gomock.Any(), gomock.Any()).Return(nil)
		sk.EXPECT().GetParams(gomock.Any()).Return(stypes.Params{}, assertErr("boom"))
		_, err := updateRewardsMultipliers(ctx, sk)
		require.ErrorContains(t, err, "reload staking params")
	})
	t.Run("write not stored", func(t *testing.T) {
		sk := newSK(t)
		sk.EXPECT().GetParams(gomock.Any()).Return(stakingParamsFixture(), nil).Times(2)
		sk.EXPECT().SetParams(gomock.Any(), gomock.Any()).Return(nil)
		_, err := updateRewardsMultipliers(ctx, sk)
		require.ErrorContains(t, err, "staking params not stored as set")
	})
	t.Run("stores and returns the new params", func(t *testing.T) {
		sk := newSK(t)
		stored := paramsStore(sk, stakingParamsFixture())
		got, err := updateRewardsMultipliers(ctx, sk)
		require.NoError(t, err)
		want := upgradedStakingParams()
		require.True(t, want.Equal(&got))
		require.True(t, want.Equal(stored))
	})
}

// ---------------------------------------------------------------------------
// lookupTokenTypeMultiplier / lookupPeriodMultiplier — fall-back behaviour
// ---------------------------------------------------------------------------

func TestLookupMultipliers_HitAndMissFallback(t *testing.T) {
	params := stypes.Params{
		TokenTypes: []stypes.TokenTypeInfo{
			{TokenType: 0, RewardsMultiplier: math.LegacyMustNewDecFromStr("0.5")},
			{TokenType: 1, RewardsMultiplier: math.LegacyOneDec()},
		},
		Periods: []stypes.Period{
			{PeriodType: 2, RewardsMultiplier: math.LegacyMustNewDecFromStr("1.16")},
		},
	}

	require.True(t, math.LegacyMustNewDecFromStr("0.5").Equal(lookupTokenTypeMultiplier(params, 0)))
	require.True(t, math.LegacyOneDec().Equal(lookupTokenTypeMultiplier(params, 1)))
	// Miss → 1.0 fallback.
	require.True(t, math.LegacyOneDec().Equal(lookupTokenTypeMultiplier(params, 99)))

	require.True(t, math.LegacyMustNewDecFromStr("1.16").Equal(lookupPeriodMultiplier(params, 2)))
	require.True(t, math.LegacyOneDec().Equal(lookupPeriodMultiplier(params, 99)))
}

// ---------------------------------------------------------------------------
// Trivial wrappers — exercised for coverage / regression-safety
// ---------------------------------------------------------------------------

func TestGetUpgradeHeight_KnownChain(t *testing.T) {
	ctx := testCtx(t, netconf.TestChainID, 0)
	h, ok := GetUpgradeHeight(ctx)
	require.True(t, ok)
	require.Equal(t, int64(500), h)
}

func TestGetUpgradeHeight_UnknownChain(t *testing.T) {
	ctx := testCtx(t, "no-such-chain", 0)
	_, ok := GetUpgradeHeight(ctx)
	require.False(t, ok)
}

func TestGetUpgradeHeight_AeneidAndMainnet(t *testing.T) {
	for chainID, want := range map[string]int64{netconf.AeneidChainID: 28_080_000, netconf.StoryChainID: 26_488_000} {
		h, ok := GetUpgradeHeight(testCtx(t, chainID, 0))
		require.Truef(t, ok, "%s resolved no fork height", chainID)
		require.Equalf(t, want, h, "%s fork height", chainID)
	}
}

// Two forks at one height would both schedule a plan in the same PreBlocker,
// and the second would replace the first.
func TestForkHeightIsAfterV181(t *testing.T) {
	for chainID, upgrades := range netconf.UpgradeHistories {
		v181Height, v181OK := upgrades[netconf.V181]
		frontinusHeight, frontinusOK := upgrades[netconf.Frontinus]
		if v181OK && frontinusOK {
			require.Greaterf(t, frontinusHeight, v181Height, "%s registers v1.9.0 at or before v1.8.1", chainID)
		}
	}
}

// TestRecalculateCubicWeights_SkipFullyUnbonded validates that a validator
// with DelegatorShares == 0 (fully unbonded) skips the cubic recalc loop.
// Without this, the existing one-validator test misses the skip branch.
func TestRecalculateCubicWeights_SkipFullyUnbonded(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	sk := frontinus_mocks.NewMockStakingKeeper(ctrl)
	dk := frontinus_mocks.NewMockDistributionKeeper(ctrl)

	valAddrBytes := make([]byte, 20)
	valAddrBytes[0] = 3
	valAddr := sdk.ValAddress(valAddrBytes)

	unbondedVal := stypes.Validator{
		OperatorAddress: valAddr.String(),
		Tokens:          math.ZeroInt(),
		DelegatorShares: math.LegacyZeroDec(), // ← triggers skip
	}

	sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{unbondedVal}, nil)
	// No GetValidatorDelegations / SetValidator calls expected — controlled by skip.

	ctx := testCtx(t, netconf.TestChainID, 500)
	require.NoError(t, recalculateCubicWeights(ctx, sk, dk, stakingParamsFixture()))
}

// Distribution's RewardsShares -> stake conversion rounds, visibly so for weights
// far under one (here a 1e-18 locked multiplier makes them ~1e-9). The starting
// stake must not exceed the stake distribution computes later, or it cuts the
// delegation's stake to its integer part (zero) and logs [MONITOR].
func TestRecalculateCubicWeights_LockedStartingStake(t *testing.T) {
	ctrl := gomock.NewController(t)
	sk := frontinus_mocks.NewMockStakingKeeper(ctrl)
	dk := frontinus_mocks.NewMockDistributionKeeper(ctrl)

	valAddr := sdk.ValAddress(make([]byte, 20))
	ip := func(n int64) math.Int { return math.NewInt(n).Mul(math.NewInt(1_000_000_000)) }
	stakes := []int64{1000, 1024, 3072} // the localnet's locked val2
	total := math.ZeroInt()
	for _, n := range stakes {
		total = total.Add(ip(n))
	}
	val := stypes.Validator{
		OperatorAddress: valAddr.String(), Tokens: total, DelegatorShares: math.LegacyNewDecFromInt(total),
		SupportTokenType: 0,
	}
	var dels []stypes.Delegation
	pds := map[string]stypes.PeriodDelegation{}
	for i, n := range stakes {
		b := make([]byte, 20)
		b[0] = byte(i + 1)
		delAddr := sdk.AccAddress(b)
		shares := math.LegacyNewDecFromInt(ip(n))
		dels = append(dels, stypes.Delegation{DelegatorAddress: delAddr.String(), ValidatorAddress: valAddr.String(), Shares: shares})
		pds[delAddr.String()] = stypes.PeriodDelegation{
			DelegatorAddress: delAddr.String(), ValidatorAddress: valAddr.String(), PeriodDelegationId: "0", Shares: shares,
		}
	}

	sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{val}, nil)
	sk.EXPECT().GetValidatorDelegations(gomock.Any(), gomock.Any()).Return(dels, nil).Times(2)
	sk.EXPECT().GetAllPeriodDelegationsByDelAndValAddr(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, d sdk.AccAddress, _ sdk.ValAddress) ([]stypes.PeriodDelegation, error) {
			return []stypes.PeriodDelegation{pds[d.String()]}, nil
		}).Times(2 * len(stakes))
	sk.EXPECT().SetPeriodDelegation(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(len(stakes))
	rs := map[string]math.LegacyDec{}
	sk.EXPECT().SetDelegation(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, d stypes.Delegation) error {
		rs[d.DelegatorAddress] = d.RewardsShares
		return nil
	}).Times(len(stakes))
	var postVal stypes.Validator
	sk.EXPECT().SetValidator(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, v stypes.Validator) error {
		postVal = v
		return nil
	})
	dk.EXPECT().GetDelegatorStartingInfo(gomock.Any(), gomock.Any(), gomock.Any()).Return(dtypes.DelegatorStartingInfo{}, nil).Times(len(stakes))
	start := map[string]math.LegacyDec{}
	dk.EXPECT().SetDelegatorStartingInfo(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ sdk.ValAddress, d sdk.AccAddress, info dtypes.DelegatorStartingInfo) error {
			start[d.String()] = info.RewardsStake
			return nil
		}).Times(len(stakes))

	ctx := testCtx(t, netconf.TestChainID, 500)
	params := upgradedStakingParams()
	params.TokenTypes[0].RewardsMultiplier = math.LegacySmallestDec()
	require.NoError(t, recalculateCubicWeights(ctx, sk, dk, params))

	require.Equal(t, "0.000000031064771072", postVal.RewardsTokens.String())
	rawOverCurrent := 0
	for _, d := range dels {
		r := rs[d.DelegatorAddress]
		current := postVal.RewardsTokensFromRewardsSharesZeroSafe(r) // CalculateDelegationRewards
		require.True(t, start[d.DelegatorAddress].LTE(current),
			"%s: starting stake %s > current %s", d.DelegatorAddress, start[d.DelegatorAddress], current)
		require.True(t, start[d.DelegatorAddress].IsPositive())
		if r.GT(current) {
			rawOverCurrent++
		}
	}
	// The raw RewardsShares would have exceeded the current stake for the
	// 1000 and 1024 IP delegations.
	require.Equal(t, 2, rawOverCurrent)
}

// Locked validators built by random deposits and 1-5% slashes, through the
// staking and distribution conversions the runtime uses: the delegations'
// starting stakes never add up to more than the validator's RewardsTokens with
// the locked multiplier, so they cannot claim more than allocated, even once
// slashes take a validator's total weight under one. With 1e-18 they do.
func TestLockedMultiplier_StartingStakesWithinRewardsTokens(t *testing.T) {
	scale := math.LegacyNewDecFromInt(CubicWeightScale)
	overs := func(mult math.LegacyDec) int {
		rng := rand.New(rand.NewSource(11))
		n := 0
		for trial := 0; trial < 2000; trial++ {
			val := stypes.Validator{Tokens: math.ZeroInt(), DelegatorShares: math.LegacyZeroDec(),
				RewardsTokens: math.LegacyZeroDec(), DelegatorRewardsShares: math.LegacyZeroDec()}
			var rs []math.LegacyDec
			for d := 0; d < 1+rng.Intn(30); d++ {
				ipAmt := int64(1024)
				switch rng.Intn(3) {
				case 1:
					ipAmt += rng.Int63n(4000)
				case 2:
					ipAmt += rng.Int63n(10_000_000)
				}
				amt := math.NewInt(ipAmt).Mul(math.NewInt(1_000_000_000))
				var issued math.LegacyDec
				val, _, issued = val.AddTokensFromDelZeroSafe(amt, addressRewardsShares(amt, amt, scale, mult, math.LegacyOneDec()))
				rs = append(rs, issued)
				if rng.Intn(2) == 0 {
					f := math.LegacyNewDecWithPrec(int64(1+rng.Intn(5)), 2)
					val = val.RemoveTokensCubic(f.MulInt(val.Tokens).TruncateInt())
				}
			}
			for s := 0; s < rng.Intn(8); s++ {
				val = val.RemoveTokensCubic(math.LegacyNewDecWithPrec(5, 2).MulInt(val.Tokens).TruncateInt())
			}
			sum := math.LegacyZeroDec()
			for _, r := range rs {
				sum = sum.Add(val.RewardsTokensFromRewardsSharesTruncatedZeroSafe(r))
			}
			if sum.GT(val.RewardsTokens) {
				n++
			}
		}
		return n
	}
	require.Zero(t, overs(NewLockedTokenMultiplier))
	require.Positive(t, overs(math.LegacySmallestDec()), "the 1e-18 control must over-claim")
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

type stringErr string

func (e stringErr) Error() string { return string(e) }

func assertErr(msg string) error { return stringErr(msg) }

// silence unused import linter for dtypes (referenced by mock signatures)
var _ = dtypes.ErrNoValidatorCommission

// ---------------------------------------------------------------------------
// fee pool adapter, error paths and verify invariants
// ---------------------------------------------------------------------------

var errBoom = errors.New("boom")

// distrAccountKeeper only serves the module address distrkeeper.NewKeeper checks.
type distrAccountKeeper struct {
	dtypes.AccountKeeper
}

func (distrAccountKeeper) GetModuleAddress(name string) sdk.AccAddress {
	return authtypes.NewModuleAddress(name)
}

func TestDistrKeeperFeePoolAdapter(t *testing.T) {
	key := storetypes.NewKVStoreKey(dtypes.StoreKey)
	ctx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("fee_pool_transient")).Ctx
	k := distrKeeper{distrkeeper.NewKeeper(moduletestutil.MakeTestEncodingConfig().Codec, runtime.NewKVStoreService(key),
		distrAccountKeeper{}, nil, nil, authtypes.FeeCollectorName, authtypes.NewModuleAddress("gov").String())}

	want := dtypes.FeePool{Ubi: sdk.DecCoins{sdk.NewDecCoinFromDec("stake", math.LegacyMustNewDecFromStr("1.5"))}}
	require.NoError(t, k.SetFeePool(ctx, want))
	got, err := k.GetFeePool(ctx)
	require.NoError(t, err)
	require.Equal(t, want.Ubi.String(), got.Ubi.String())
}

func testAddrs() (sdk.ValAddress, sdk.AccAddress) {
	valBz := make([]byte, 20)
	valBz[0] = 2
	delBz := make([]byte, 20)
	delBz[0] = 1

	return sdk.ValAddress(valBz), sdk.AccAddress(delBz)
}

// moveRemainderToUbi stops at the first failing step and returns its error.
func TestMoveRemainderToUbi_Errors(t *testing.T) {
	valAddr, _ := testAddrs()
	residue := sdk.DecCoins{sdk.NewDecCoinFromDec("stake", math.LegacyOneDec())}
	steps := []string{"get fee pool", "get outstanding", "get current", "set current", "set outstanding", "set commission", "set fee pool"}

	for failAt, name := range steps {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			dk := frontinus_mocks.NewMockDistributionKeeper(ctrl)
			ret := func(i int) error {
				if i == failAt {
					return errBoom
				}

				return nil
			}
			calls := []func(){
				func() { dk.EXPECT().GetFeePool(gomock.Any()).Return(dtypes.FeePool{}, ret(0)) },
				func() {
					dk.EXPECT().GetValidatorOutstandingRewards(gomock.Any(), valAddr).
						Return(dtypes.ValidatorOutstandingRewards{Rewards: residue}, ret(1))
				},
				func() {
					dk.EXPECT().GetValidatorCurrentRewards(gomock.Any(), valAddr).
						Return(dtypes.ValidatorCurrentRewards{Rewards: residue}, ret(2))
				},
				func() { dk.EXPECT().SetValidatorCurrentRewards(gomock.Any(), valAddr, gomock.Any()).Return(ret(3)) },
				func() { dk.EXPECT().SetValidatorOutstandingRewards(gomock.Any(), valAddr, gomock.Any()).Return(ret(4)) },
				func() {
					dk.EXPECT().SetValidatorAccumulatedCommission(gomock.Any(), valAddr, gomock.Any()).Return(ret(5))
				},
				func() { dk.EXPECT().SetFeePool(gomock.Any(), gomock.Any()).Return(ret(6)) },
			}
			for i := 0; i <= failAt; i++ {
				calls[i]()
			}

			err := moveRemainderToUbi(testCtx(t, netconf.TestChainID, 500), dk,
				[]stypes.Validator{{OperatorAddress: valAddr.String()}})
			require.ErrorIs(t, err, errBoom)
		})
	}

	t.Run("bad validator address", func(t *testing.T) {
		dk := frontinus_mocks.NewMockDistributionKeeper(gomock.NewController(t))
		dk.EXPECT().GetFeePool(gomock.Any()).Return(dtypes.FeePool{}, nil)
		require.Error(t, moveRemainderToUbi(testCtx(t, netconf.TestChainID, 500), dk,
			[]stypes.Validator{{OperatorAddress: "not-an-address"}}))
	})

	t.Run("empty current rewards are not rewritten", func(t *testing.T) {
		dk := frontinus_mocks.NewMockDistributionKeeper(gomock.NewController(t))
		dk.EXPECT().GetFeePool(gomock.Any()).Return(dtypes.FeePool{}, nil)
		dk.EXPECT().GetValidatorOutstandingRewards(gomock.Any(), valAddr).Return(dtypes.ValidatorOutstandingRewards{}, nil)
		dk.EXPECT().GetValidatorCurrentRewards(gomock.Any(), valAddr).Return(dtypes.ValidatorCurrentRewards{Period: 3}, nil)
		dk.EXPECT().SetValidatorOutstandingRewards(gomock.Any(), valAddr, gomock.Any()).Return(nil)
		dk.EXPECT().SetValidatorAccumulatedCommission(gomock.Any(), valAddr, gomock.Any()).Return(nil)
		dk.EXPECT().SetFeePool(gomock.Any(), gomock.Any()).Return(nil)
		require.NoError(t, moveRemainderToUbi(testCtx(t, netconf.TestChainID, 500), dk,
			[]stypes.Validator{{OperatorAddress: valAddr.String()}}))
	})
}

// withdrawAllRewards returns the first error; a validator without commission is not one.
func TestWithdrawAllRewards_Errors(t *testing.T) {
	valAddr, delAddr := testAddrs()
	val := stypes.Validator{OperatorAddress: valAddr.String()}
	del := stypes.Delegation{DelegatorAddress: delAddr.String(), ValidatorAddress: valAddr.String()}

	for _, tc := range []struct {
		name  string
		setup func(sk *frontinus_mocks.MockStakingKeeper, dk *frontinus_mocks.MockDistributionKeeper)
	}{
		{"get validators", func(sk *frontinus_mocks.MockStakingKeeper, _ *frontinus_mocks.MockDistributionKeeper) {
			sk.EXPECT().GetAllValidators(gomock.Any()).Return(nil, errBoom)
		}},
		{"withdraw commission", func(sk *frontinus_mocks.MockStakingKeeper, dk *frontinus_mocks.MockDistributionKeeper) {
			sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{val}, nil)
			dk.EXPECT().WithdrawValidatorCommission(gomock.Any(), valAddr).Return(nil, errBoom)
		}},
		{"get delegations", func(sk *frontinus_mocks.MockStakingKeeper, dk *frontinus_mocks.MockDistributionKeeper) {
			sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{val}, nil)
			dk.EXPECT().WithdrawValidatorCommission(gomock.Any(), valAddr).Return(nil, dtypes.ErrNoValidatorCommission)
			sk.EXPECT().GetValidatorDelegations(gomock.Any(), valAddr).Return(nil, errBoom)
		}},
		{"withdraw delegation", func(sk *frontinus_mocks.MockStakingKeeper, dk *frontinus_mocks.MockDistributionKeeper) {
			sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{val}, nil)
			dk.EXPECT().WithdrawValidatorCommission(gomock.Any(), valAddr).Return(sdk.Coins{}, nil)
			sk.EXPECT().GetValidatorDelegations(gomock.Any(), valAddr).Return([]stypes.Delegation{del}, nil)
			dk.EXPECT().WithdrawDelegationRewards(gomock.Any(), delAddr, valAddr).Return(nil, errBoom)
		}},
		{"cleanup", func(sk *frontinus_mocks.MockStakingKeeper, dk *frontinus_mocks.MockDistributionKeeper) {
			sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{val}, nil)
			dk.EXPECT().WithdrawValidatorCommission(gomock.Any(), valAddr).Return(sdk.Coins{}, nil)
			sk.EXPECT().GetValidatorDelegations(gomock.Any(), valAddr).Return(nil, nil)
			dk.EXPECT().GetFeePool(gomock.Any()).Return(dtypes.FeePool{}, errBoom)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			sk := frontinus_mocks.NewMockStakingKeeper(ctrl)
			dk := frontinus_mocks.NewMockDistributionKeeper(ctrl)
			tc.setup(sk, dk)
			require.ErrorIs(t, withdrawAllRewards(testCtx(t, netconf.TestChainID, 500), sk, dk), errBoom)
		})
	}

	for _, tc := range []struct {
		name string
		val  stypes.Validator
		del  stypes.Delegation
	}{
		{"bad validator address", stypes.Validator{OperatorAddress: "bad"}, del},
		{"bad delegator address", val, stypes.Delegation{DelegatorAddress: "bad", ValidatorAddress: valAddr.String()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			sk := frontinus_mocks.NewMockStakingKeeper(ctrl)
			dk := frontinus_mocks.NewMockDistributionKeeper(ctrl)
			sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{tc.val}, nil)
			dk.EXPECT().WithdrawValidatorCommission(gomock.Any(), gomock.Any()).Return(sdk.Coins{}, nil).AnyTimes()
			sk.EXPECT().GetValidatorDelegations(gomock.Any(), gomock.Any()).Return([]stypes.Delegation{tc.del}, nil).AnyTimes()
			require.Error(t, withdrawAllRewards(testCtx(t, netconf.TestChainID, 500), sk, dk))
		})
	}
}

// verifyUpgrade rejects every broken post-upgrade invariant.
func TestVerifyUpgrade_InvariantViolations(t *testing.T) {
	valAddr, delAddr := testAddrs()
	tenIP := math.LegacyNewDecFromInt(math.NewInt(10_000_000_000))
	cubic := math.LegacyNewDec(1000) // (10 IP)^3 x 1.0 x 1.0
	good := func() (stypes.Validator, stypes.Delegation, stypes.PeriodDelegation, dtypes.DelegatorStartingInfo, minttypes.Params) {
		return stypes.Validator{
				OperatorAddress: valAddr.String(), Tokens: math.NewInt(10_000_000_000), DelegatorShares: tenIP,
				SupportTokenType: 1, RewardsTokens: cubic, DelegatorRewardsShares: cubic,
			}, stypes.Delegation{
				DelegatorAddress: delAddr.String(), ValidatorAddress: valAddr.String(), Shares: tenIP, RewardsShares: cubic,
			}, stypes.PeriodDelegation{
				DelegatorAddress: delAddr.String(), ValidatorAddress: valAddr.String(), PeriodDelegationId: "0",
				Shares: tenIP, RewardsShares: cubic,
			}, dtypes.DelegatorStartingInfo{Height: 499, RewardsStake: cubic},
			mintParamsFixture
	}
	nonZero := sdk.DecCoins{sdk.NewDecCoinFromDec("stake", math.LegacyOneDec())}

	for _, tc := range []struct {
		name           string
		mutate         func(*stypes.Validator, *stypes.Delegation, *stypes.PeriodDelegation, *dtypes.DelegatorStartingInfo, *minttypes.Params)
		outstanding    sdk.DecCoins
		commission     sdk.DecCoins
		noSchedule     bool
		mutateSchedule func(*minttypes.ExtraEmission)
		stakingParams  *stypes.Params
		want           string
	}{
		{name: "negative tokens", want: "negative validator tokens",
			mutate: func(v *stypes.Validator, _ *stypes.Delegation, _ *stypes.PeriodDelegation, _ *dtypes.DelegatorStartingInfo, _ *minttypes.Params) {
				v.Tokens = math.NewInt(-1)
			}},
		{name: "negative rewards tokens", want: "negative rewards tokens",
			mutate: func(v *stypes.Validator, _ *stypes.Delegation, _ *stypes.PeriodDelegation, _ *dtypes.DelegatorStartingInfo, _ *minttypes.Params) {
				v.RewardsTokens = math.LegacyNewDec(-1)
			}},
		{name: "outstanding left", want: "outstanding rewards not zeroed", outstanding: nonZero},
		{name: "commission left", want: "accumulated commission not zeroed", commission: nonZero},
		{name: "negative delegation weight", want: "negative delegation RewardsShares",
			mutate: func(_ *stypes.Validator, d *stypes.Delegation, _ *stypes.PeriodDelegation, _ *dtypes.DelegatorStartingInfo, _ *minttypes.Params) {
				d.RewardsShares = math.LegacyNewDec(-1)
			}},
		{name: "validator sum mismatch", want: "rewards shares mismatch",
			mutate: func(v *stypes.Validator, _ *stypes.Delegation, _ *stypes.PeriodDelegation, _ *dtypes.DelegatorStartingInfo, _ *minttypes.Params) {
				v.DelegatorRewardsShares = math.LegacyNewDec(1001)
			}},
		{name: "rewards tokens not 1:1", want: "1:1 ratio violated",
			mutate: func(v *stypes.Validator, _ *stypes.Delegation, _ *stypes.PeriodDelegation, _ *dtypes.DelegatorStartingInfo, _ *minttypes.Params) {
				v.RewardsTokens = math.LegacyNewDec(1001)
			}},
		{name: "period delegation not cubic", want: "period_delegation cubic weight mismatch",
			mutate: func(_ *stypes.Validator, _ *stypes.Delegation, p *stypes.PeriodDelegation, _ *dtypes.DelegatorStartingInfo, _ *minttypes.Params) {
				p.RewardsShares = math.LegacyNewDec(999)
			}},
		{name: "starting height not H-1", want: "startingInfo.Height not reset to H-1",
			mutate: func(_ *stypes.Validator, _ *stypes.Delegation, _ *stypes.PeriodDelegation, s *dtypes.DelegatorStartingInfo, _ *minttypes.Params) {
				s.Height = 500
			}},
		{name: "starting stake mismatch", want: "startingInfo.RewardsStake mismatch",
			mutate: func(_ *stypes.Validator, _ *stypes.Delegation, _ *stypes.PeriodDelegation, s *dtypes.DelegatorStartingInfo, _ *minttypes.Params) {
				s.RewardsStake = math.LegacyNewDec(1)
			}},
		{name: "blocks per year changed", want: "mint params changed",
			mutate: func(_ *stypes.Validator, _ *stypes.Delegation, _ *stypes.PeriodDelegation, _ *dtypes.DelegatorStartingInfo, m *minttypes.Params) {
				m.BlocksPerYear = 13_722_521
			}},
		{name: "inflation changed", want: "mint params changed",
			mutate: func(_ *stypes.Validator, _ *stypes.Delegation, _ *stypes.PeriodDelegation, _ *dtypes.DelegatorStartingInfo, m *minttypes.Params) {
				m.InflationsPerYear = math.LegacyOneDec()
			}},
		{name: "period multipliers not updated", want: "period rewards multiplier not updated",
			stakingParams: func() *stypes.Params { p := stakingParamsFixture(); return &p }()},
		{name: "locked multiplier not updated", want: "token type rewards multiplier not updated",
			stakingParams: func() *stypes.Params {
				p := upgradedStakingParams()
				p.TokenTypes[0].RewardsMultiplier = math.LegacyMustNewDecFromStr("0.025")
				return &p
			}()},
		{name: "unlocked multiplier not updated", want: "token type rewards multiplier not updated",
			stakingParams: func() *stypes.Params {
				p := upgradedStakingParams()
				p.TokenTypes[1].RewardsMultiplier = math.LegacyMustNewDecFromStr("2")
				return &p
			}()},
		{name: "schedule missing", want: "extra emission not stored", noSchedule: true},
		{name: "schedule cap", want: "extra emission schedule mismatch",
			mutateSchedule: func(e *minttypes.ExtraEmission) { e.Cap = e.Cap.AddRaw(1) }},
		{name: "schedule end", want: "extra emission schedule mismatch",
			mutateSchedule: func(e *minttypes.ExtraEmission) { e.EndTime++ }},
		{name: "schedule ceiling", want: "extra emission schedule mismatch",
			mutateSchedule: func(e *minttypes.ExtraEmission) { e.PerBlockCeiling = e.PerBlockCeiling.AddRaw(1) }},
		{name: "schedule minted", want: "extra emission schedule mismatch",
			mutateSchedule: func(e *minttypes.ExtraEmission) { e.Minted = math.OneInt() }},
		{name: "schedule last block time", want: "extra emission schedule mismatch",
			mutateSchedule: func(e *minttypes.ExtraEmission) { e.LastBlockTime++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, d, p, s, m := good()
			if tc.mutate != nil {
				tc.mutate(&v, &d, &p, &s, &m)
			}
			ctrl := gomock.NewController(t)
			sk := frontinus_mocks.NewMockStakingKeeper(ctrl)
			dk := frontinus_mocks.NewMockDistributionKeeper(ctrl)
			mk := frontinus_mocks.NewMockMintKeeper(ctrl)
			sp := upgradedStakingParams()
			if tc.stakingParams != nil {
				sp = *tc.stakingParams
			}
			sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{v}, nil).AnyTimes()
			sk.EXPECT().GetParams(gomock.Any()).Return(sp, nil).AnyTimes()
			sk.EXPECT().GetValidatorDelegations(gomock.Any(), gomock.Any()).Return([]stypes.Delegation{d}, nil).AnyTimes()
			sk.EXPECT().GetAllPeriodDelegationsByDelAndValAddr(gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]stypes.PeriodDelegation{p}, nil).AnyTimes()
			dk.EXPECT().GetValidatorOutstandingRewards(gomock.Any(), gomock.Any()).
				Return(dtypes.ValidatorOutstandingRewards{Rewards: tc.outstanding}, nil).AnyTimes()
			dk.EXPECT().GetValidatorAccumulatedCommission(gomock.Any(), gomock.Any()).
				Return(dtypes.ValidatorAccumulatedCommission{Commission: tc.commission}, nil).AnyTimes()
			dk.EXPECT().GetDelegatorStartingInfo(gomock.Any(), gomock.Any(), gomock.Any()).Return(s, nil).AnyTimes()
			mk.EXPECT().GetParams(gomock.Any()).Return(m, nil).AnyTimes()
			ctx := testCtx(t, netconf.TestChainID, 500)
			schedule, err := newExtraEmission(ctx)
			require.NoError(t, err)
			if tc.mutateSchedule != nil {
				tc.mutateSchedule(&schedule)
			}
			mk.EXPECT().GetExtraEmission(gomock.Any()).Return(schedule, !tc.noSchedule, nil).AnyTimes()

			err = verifyUpgrade(ctx, sk, dk, mk, mintParamsFixture)
			require.ErrorContains(t, err, tc.want)
		})
	}

	t.Run("all invariants hold", func(t *testing.T) {
		v, d, p, s, m := good()
		ctrl := gomock.NewController(t)
		sk := frontinus_mocks.NewMockStakingKeeper(ctrl)
		dk := frontinus_mocks.NewMockDistributionKeeper(ctrl)
		mk := frontinus_mocks.NewMockMintKeeper(ctrl)
		sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{v}, nil)
		sk.EXPECT().GetParams(gomock.Any()).Return(upgradedStakingParams(), nil)
		sk.EXPECT().GetValidatorDelegations(gomock.Any(), gomock.Any()).Return([]stypes.Delegation{d}, nil).Times(2)
		sk.EXPECT().GetAllPeriodDelegationsByDelAndValAddr(gomock.Any(), gomock.Any(), gomock.Any()).Return([]stypes.PeriodDelegation{p}, nil).Times(2)
		dk.EXPECT().GetValidatorOutstandingRewards(gomock.Any(), gomock.Any()).Return(dtypes.ValidatorOutstandingRewards{}, nil)
		dk.EXPECT().GetValidatorAccumulatedCommission(gomock.Any(), gomock.Any()).Return(dtypes.ValidatorAccumulatedCommission{}, nil)
		dk.EXPECT().GetDelegatorStartingInfo(gomock.Any(), gomock.Any(), gomock.Any()).Return(s, nil)
		mk.EXPECT().GetParams(gomock.Any()).Return(m, nil)
		ctx := testCtx(t, netconf.TestChainID, 500)
		schedule, err := newExtraEmission(ctx)
		require.NoError(t, err)
		mk.EXPECT().GetExtraEmission(gomock.Any()).Return(schedule, true, nil)
		require.NoError(t, verifyUpgrade(ctx, sk, dk, mk, mintParamsFixture))
	})
}

// A stake under 0.000001 IP (1,000 gwei) has zero weight after the fork, and
// the upgrade still verifies.
func TestVerifyUpgrade_LockedDustWeighsZero(t *testing.T) {
	valAddr, delAddr := testAddrs()
	dust := math.LegacyNewDecFromInt(math.NewInt(500))
	zero := math.LegacyZeroDec()
	v := stypes.Validator{
		OperatorAddress: valAddr.String(), Tokens: math.NewInt(500), DelegatorShares: dust,
		SupportTokenType: 0, RewardsTokens: zero, DelegatorRewardsShares: zero,
	}
	d := stypes.Delegation{DelegatorAddress: delAddr.String(), ValidatorAddress: valAddr.String(), Shares: dust, RewardsShares: zero}
	p := stypes.PeriodDelegation{
		DelegatorAddress: delAddr.String(), ValidatorAddress: valAddr.String(), PeriodDelegationId: "0",
		Shares: dust, RewardsShares: zero,
	}
	ctrl := gomock.NewController(t)
	sk := frontinus_mocks.NewMockStakingKeeper(ctrl)
	dk := frontinus_mocks.NewMockDistributionKeeper(ctrl)
	mk := frontinus_mocks.NewMockMintKeeper(ctrl)
	sk.EXPECT().GetAllValidators(gomock.Any()).Return([]stypes.Validator{v}, nil)
	sk.EXPECT().GetParams(gomock.Any()).Return(upgradedStakingParams(), nil)
	sk.EXPECT().GetValidatorDelegations(gomock.Any(), gomock.Any()).Return([]stypes.Delegation{d}, nil).Times(2)
	sk.EXPECT().GetAllPeriodDelegationsByDelAndValAddr(gomock.Any(), gomock.Any(), gomock.Any()).Return([]stypes.PeriodDelegation{p}, nil).Times(2)
	dk.EXPECT().GetValidatorOutstandingRewards(gomock.Any(), gomock.Any()).Return(dtypes.ValidatorOutstandingRewards{}, nil)
	dk.EXPECT().GetValidatorAccumulatedCommission(gomock.Any(), gomock.Any()).Return(dtypes.ValidatorAccumulatedCommission{}, nil)
	dk.EXPECT().GetDelegatorStartingInfo(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(dtypes.DelegatorStartingInfo{Height: 499, RewardsStake: zero}, nil)
	mk.EXPECT().GetParams(gomock.Any()).Return(mintParamsFixture, nil)
	ctx := testCtx(t, netconf.TestChainID, 500)
	schedule, err := newExtraEmission(ctx)
	require.NoError(t, err)
	mk.EXPECT().GetExtraEmission(gomock.Any()).Return(schedule, true, nil)
	require.NoError(t, verifyUpgrade(ctx, sk, dk, mk, mintParamsFixture))
}

func TestDelegationStartingHeight(t *testing.T) {
	h, err := delegationStartingHeight(testCtx(t, netconf.TestChainID, 500))
	require.NoError(t, err)
	require.Equal(t, uint64(499), h)

	_, err = delegationStartingHeight(testCtx(t, netconf.TestChainID, 0))
	require.Error(t, err)
}

// ---------------------------------------------------------------------------
// per-address cubic weights
// ---------------------------------------------------------------------------

// fakeWorld is an in-memory staking, distribution and mint state for the
// handler. The failAt-th keeper call fails, so a sweep over failAt drives
// every error branch.
type fakeWorld struct {
	params stypes.Params
	vals   []stypes.Validator
	dels   map[string][]stypes.Delegation       // by validator
	pds    map[string][]stypes.PeriodDelegation // by delegator|validator
	start  map[string]dtypes.DelegatorStartingInfo
	mint   *minttypes.ExtraEmission

	calls, failAt int
}

func pdKey(del, val string) string { return del + "|" + val }

func (w *fakeWorld) fail() error {
	w.calls++
	if w.calls == w.failAt {
		return errBoom
	}

	return nil
}

func (w *fakeWorld) GetParams(context.Context) (stypes.Params, error) { return w.params, w.fail() }

func (w *fakeWorld) SetParams(_ context.Context, p stypes.Params) error {
	w.params = p
	return w.fail()
}

func (w *fakeWorld) GetAllValidators(context.Context) ([]stypes.Validator, error) {
	return append([]stypes.Validator{}, w.vals...), w.fail()
}

func (w *fakeWorld) SetValidator(_ context.Context, v stypes.Validator) error {
	for i := range w.vals {
		if w.vals[i].OperatorAddress == v.OperatorAddress {
			w.vals[i] = v
		}
	}
	return w.fail()
}

func (w *fakeWorld) GetValidatorDelegations(_ context.Context, v sdk.ValAddress) ([]stypes.Delegation, error) {
	return append([]stypes.Delegation{}, w.dels[v.String()]...), w.fail()
}

func (w *fakeWorld) SetDelegation(_ context.Context, d stypes.Delegation) error {
	ds := w.dels[d.ValidatorAddress]
	for i := range ds {
		if ds[i].DelegatorAddress == d.DelegatorAddress {
			ds[i] = d
		}
	}
	return w.fail()
}

func (w *fakeWorld) GetAllPeriodDelegationsByDelAndValAddr(_ context.Context, d sdk.AccAddress, v sdk.ValAddress) ([]stypes.PeriodDelegation, error) {
	return append([]stypes.PeriodDelegation{}, w.pds[pdKey(d.String(), v.String())]...), w.fail()
}

func (w *fakeWorld) SetPeriodDelegation(_ context.Context, d sdk.AccAddress, v sdk.ValAddress, pd stypes.PeriodDelegation) error {
	ps := w.pds[pdKey(d.String(), v.String())]
	for i := range ps {
		if ps[i].PeriodDelegationId == pd.PeriodDelegationId {
			ps[i] = pd
		}
	}
	return w.fail()
}

func (w *fakeWorld) WithdrawValidatorCommission(context.Context, sdk.ValAddress) (sdk.Coins, error) {
	if err := w.fail(); err != nil {
		return nil, err
	}
	return nil, dtypes.ErrNoValidatorCommission
}

func (w *fakeWorld) WithdrawDelegationRewards(context.Context, sdk.AccAddress, sdk.ValAddress) (sdk.Coins, error) {
	return nil, w.fail()
}

func (w *fakeWorld) GetValidatorOutstandingRewards(context.Context, sdk.ValAddress) (dtypes.ValidatorOutstandingRewards, error) {
	return dtypes.ValidatorOutstandingRewards{}, w.fail()
}

func (w *fakeWorld) SetValidatorOutstandingRewards(context.Context, sdk.ValAddress, dtypes.ValidatorOutstandingRewards) error {
	return w.fail()
}

func (w *fakeWorld) GetValidatorAccumulatedCommission(context.Context, sdk.ValAddress) (dtypes.ValidatorAccumulatedCommission, error) {
	return dtypes.ValidatorAccumulatedCommission{}, w.fail()
}

func (w *fakeWorld) SetValidatorAccumulatedCommission(context.Context, sdk.ValAddress, dtypes.ValidatorAccumulatedCommission) error {
	return w.fail()
}

func (w *fakeWorld) GetValidatorCurrentRewards(context.Context, sdk.ValAddress) (dtypes.ValidatorCurrentRewards, error) {
	return dtypes.ValidatorCurrentRewards{Rewards: sdk.NewDecCoins(sdk.NewInt64DecCoin("stake", 1))}, w.fail()
}

func (w *fakeWorld) SetValidatorCurrentRewards(context.Context, sdk.ValAddress, dtypes.ValidatorCurrentRewards) error {
	return w.fail()
}

func (w *fakeWorld) GetFeePool(context.Context) (dtypes.FeePool, error) {
	return dtypes.InitialFeePool(), w.fail()
}

func (w *fakeWorld) SetFeePool(context.Context, dtypes.FeePool) error { return w.fail() }

func (w *fakeWorld) GetDelegatorStartingInfo(_ context.Context, v sdk.ValAddress, d sdk.AccAddress) (dtypes.DelegatorStartingInfo, error) {
	return w.start[pdKey(d.String(), v.String())], w.fail()
}

func (w *fakeWorld) SetDelegatorStartingInfo(_ context.Context, v sdk.ValAddress, d sdk.AccAddress, info dtypes.DelegatorStartingInfo) error {
	w.start[pdKey(d.String(), v.String())] = info
	return w.fail()
}

type fakeMint struct{ *fakeWorld }

func (m fakeMint) GetParams(context.Context) (minttypes.Params, error) {
	return mintParamsFixture, m.fail()
}

func (m fakeMint) GetExtraEmission(context.Context) (minttypes.ExtraEmission, bool, error) {
	if m.mint == nil {
		return minttypes.ExtraEmission{}, false, m.fail()
	}
	return *m.mint, true, m.fail()
}

func (m fakeMint) SetExtraEmission(_ context.Context, e minttypes.ExtraEmission) error {
	m.mint = &e
	return m.fail()
}

func gweiIP(n int64) math.Int { return math.NewInt(n).Mul(math.NewInt(1_000_000_000)) }

func newFakeWorld() *fakeWorld {
	return &fakeWorld{
		params: stakingParamsFixture(),
		dels:   map[string][]stypes.Delegation{},
		pds:    map[string][]stypes.PeriodDelegation{},
		start:  map[string]dtypes.DelegatorStartingInfo{},
	}
}

// addValidator adds a validator whose tokens equal its shares (no slash).
func (w *fakeWorld) addValidator(id byte, tokenType int32, stakes map[string]map[string]int64) sdk.ValAddress {
	bz := make([]byte, 20)
	bz[0], bz[1] = 9, id
	valAddr := sdk.ValAddress(bz)
	total := math.ZeroInt()
	for del, byID := range stakes {
		delShares := math.LegacyZeroDec()
		for pdID, ip := range byID {
			shares := math.LegacyNewDecFromInt(gweiIP(ip))
			periodType := int32(0)
			if pdID != stypes.FlexiblePeriodDelegationID {
				periodType = 3
			}
			w.pds[pdKey(del, valAddr.String())] = append(w.pds[pdKey(del, valAddr.String())], stypes.PeriodDelegation{
				DelegatorAddress: del, ValidatorAddress: valAddr.String(), PeriodDelegationId: pdID,
				Shares: shares, RewardsShares: shares, PeriodType: periodType,
			})
			delShares = delShares.Add(shares)
			total = total.Add(gweiIP(ip))
		}
		w.dels[valAddr.String()] = append(w.dels[valAddr.String()], stypes.Delegation{
			DelegatorAddress: del, ValidatorAddress: valAddr.String(), Shares: delShares, RewardsShares: delShares,
		})
	}
	w.vals = append(w.vals, stypes.Validator{
		OperatorAddress: valAddr.String(), Tokens: total, DelegatorShares: math.LegacyNewDecFromInt(total),
		SupportTokenType: tokenType, RewardsTokens: math.LegacyNewDecFromInt(total), DelegatorRewardsShares: math.LegacyNewDecFromInt(total),
	})
	return valAddr
}

func (w *fakeWorld) pd(del string, val sdk.ValAddress, id string) stypes.PeriodDelegation {
	for _, pd := range w.pds[pdKey(del, val.String())] {
		if pd.PeriodDelegationId == id {
			return pd
		}
	}
	return stypes.PeriodDelegation{}
}

func (w *fakeWorld) validator(val sdk.ValAddress) stypes.Validator {
	for _, v := range w.vals {
		if v.OperatorAddress == val.String() {
			return v
		}
	}
	return stypes.Validator{}
}

func delAddr(id byte) string {
	bz := make([]byte, 20)
	bz[0] = id
	return sdk.AccAddress(bz).String()
}

// splitWorld: a is split over two unlocked validators and also holds a locked
// stake; b holds one unlocked validator in two period delegations.
func splitWorld() (*fakeWorld, sdk.ValAddress, sdk.ValAddress, sdk.ValAddress) {
	w := newFakeWorld()
	a, b := delAddr(1), delAddr(2)
	flex := stypes.FlexiblePeriodDelegationID
	u1 := w.addValidator(1, 1, map[string]map[string]int64{a: {flex: 1000}, b: {flex: 1500, "5": 500}})
	u2 := w.addValidator(2, 1, map[string]map[string]int64{a: {flex: 1000}})
	l := w.addValidator(3, 0, map[string]map[string]int64{a: {flex: 2000}})
	w.addValidator(4, 1, nil)
	w.vals[3].DelegatorShares = math.LegacyZeroDec()

	return w, u1, u2, l
}

// A delegator split over validators and token types gets the weight of its
// whole stake: a's 1000 + 1000 unlocked and 2000 locked IP weigh 4000^3. Runs
// the whole handler, verification included.
func TestRunFrontinusUpgrade_SplitStakeWeighsAsOne(t *testing.T) {
	w, u1, u2, l := splitWorld()
	a, b := delAddr(1), delAddr(2)
	flex := stypes.FlexiblePeriodDelegationID

	ctx := testCtx(t, netconf.TestChainID, 500)
	require.NoError(t, runFrontinusUpgrade(ctx, w, w, fakeMint{w}))

	xa2 := math.LegacyNewDec(4000 * 4000)
	xb2 := math.LegacyNewDec(2000 * 2000)
	require.Equal(t, math.LegacyNewDec(1000).Mul(xa2).String(), w.pd(a, u1, flex).RewardsShares.String())
	require.Equal(t, math.LegacyNewDec(1000).Mul(xa2).String(), w.pd(a, u2, flex).RewardsShares.String())
	require.Equal(t, "32000000000.000000000000000000", w.pd(a, l, flex).RewardsShares.String(), "2000 * 4000^2")
	require.Equal(t, math.LegacyNewDec(1500).Mul(xb2).String(), w.pd(b, u1, flex).RewardsShares.String())
	require.Equal(t, math.LegacyNewDec(500).Mul(xb2).String(), w.pd(b, u1, "5").RewardsShares.String())

	// a's stake over both token types weighs as one: 4000^3, not 2000^3 + 2000^3.
	aTotal := w.validator(u1).RewardsTokens.Sub(math.LegacyNewDec(2000).Mul(xb2)).
		Add(w.validator(u2).RewardsTokens).Add(w.validator(l).RewardsTokens)
	require.Equal(t, "64000000000.000000000000000000", aTotal.String(), "4000^3")
	require.Equal(t, uint64(499), w.start[pdKey(a, u1.String())].Height)
}

// Every keeper call of the handler failing in turn makes it return an error,
// never panic, and the run with no failure succeeds.
func TestRunFrontinusUpgrade_EveryKeeperErrorAborts(t *testing.T) {
	ctx := testCtx(t, netconf.TestChainID, 500)
	for failAt := 1; ; failAt++ {
		w, _, _, _ := splitWorld()
		w.failAt = failAt
		var err error
		require.NotPanics(t, func() { err = runFrontinusUpgrade(ctx, w, w, fakeMint{w}) })
		if w.calls < failAt {
			require.NoError(t, err)
			require.Greater(t, failAt, 50, "the sweep must cover the whole handler")
			return
		}
		require.ErrorIs(t, err, errBoom, "failAt %d", failAt)
	}
}

// The handler writes exactly what the staking keeper's queue computes for the
// same stake, so the queue finds nothing to rewrite after the upgrade.
func TestAddressRewardsSharesMatchesStakingKeeper(t *testing.T) {
	key := storetypes.NewKVStoreKey(stypes.StoreKey)
	cdc := moduletestutil.MakeTestEncodingConfig().Codec
	sk := stakingkeeper.NewKeeper(cdc, runtime.NewKVStoreService(key), stakingAccountKeeper{}, nil,
		authtypes.NewModuleAddress("gov").String(), addresscodec.NewBech32Codec(sdk.GetConfig().GetBech32ValidatorAddrPrefix()), addresscodec.NewBech32Codec(sdk.GetConfig().GetBech32ConsensusAddrPrefix()))
	sk.SetCubicWeightConfig(true, CubicWeightScale)

	scale := math.LegacyNewDecFromInt(CubicWeightScale)
	rng := rand.New(rand.NewSource(5))
	for i := 0; i < 2000; i++ {
		pd := math.NewInt(rng.Int63n(200_000_000) + 1).Mul(math.NewInt(rng.Int63n(1_000_000_000) + 1))
		addr := pd.Add(math.NewInt(rng.Int63n(1 << 62)))
		for _, mult := range []math.LegacyDec{NewLockedTokenMultiplier, NewUnlockedTokenMultiplier} {
			want := sk.CalculateAddressRewardsTokenAmount(pd, addr,
				stypes.TokenTypeInfo{RewardsMultiplier: mult}, stypes.Period{RewardsMultiplier: NewPeriodRewardsMultiplier})
			got := addressRewardsShares(pd, addr, scale, mult, NewPeriodRewardsMultiplier)
			require.True(t, want.Equal(got), "pd %s addr %s mult %s: keeper %s handler %s", pd, addr, mult, want, got)
		}
	}
}

// stakingAccountKeeper serves the pool addresses stakingkeeper.NewKeeper checks.
type stakingAccountKeeper struct {
	stypes.AccountKeeper
}

func (stakingAccountKeeper) GetModuleAddress(name string) sdk.AccAddress {
	return authtypes.NewModuleAddress(name)
}

func (stakingAccountKeeper) AddressCodec() address.Codec {
	return addresscodec.NewBech32Codec(sdk.GetConfig().GetBech32AccountAddrPrefix())
}

func TestDelegatorStakes_Errors(t *testing.T) {
	ctx := testCtx(t, netconf.TestChainID, 500)
	valAddr, delAddr := testAddrs()
	val := stypes.Validator{OperatorAddress: valAddr.String(), Tokens: math.OneInt(), DelegatorShares: math.LegacyOneDec()}

	for _, tc := range []struct {
		name  string
		vals  []stypes.Validator
		setup func(sk *frontinus_mocks.MockStakingKeeper)
		want  string
	}{
		{name: "bad validator address", vals: []stypes.Validator{{OperatorAddress: "bad", DelegatorShares: math.LegacyOneDec()}},
			setup: func(*frontinus_mocks.MockStakingKeeper) {}, want: "parse validator address"},
		{name: "delegations", vals: []stypes.Validator{val}, setup: func(sk *frontinus_mocks.MockStakingKeeper) {
			sk.EXPECT().GetValidatorDelegations(gomock.Any(), gomock.Any()).Return(nil, errBoom)
		}, want: "get delegations"},
		{name: "bad delegator address", vals: []stypes.Validator{val}, setup: func(sk *frontinus_mocks.MockStakingKeeper) {
			sk.EXPECT().GetValidatorDelegations(gomock.Any(), gomock.Any()).Return([]stypes.Delegation{{DelegatorAddress: "bad"}}, nil)
		}, want: "parse delegator address"},
		{name: "period delegations", vals: []stypes.Validator{val}, setup: func(sk *frontinus_mocks.MockStakingKeeper) {
			sk.EXPECT().GetValidatorDelegations(gomock.Any(), gomock.Any()).Return([]stypes.Delegation{{DelegatorAddress: delAddr.String()}}, nil)
			sk.EXPECT().GetAllPeriodDelegationsByDelAndValAddr(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errBoom)
		}, want: "get period delegations"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sk := frontinus_mocks.NewMockStakingKeeper(gomock.NewController(t))
			tc.setup(sk)
			_, err := delegatorStakes(ctx, sk, tc.vals)
			require.ErrorContains(t, err, tc.want)
		})
	}
}
