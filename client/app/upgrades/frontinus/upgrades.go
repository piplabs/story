package frontinus

import (
	"context"
	"errors"
	"fmt"

	"cosmossdk.io/math"
	upgradetypes "cosmossdk.io/x/upgrade/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	distrkeeper "github.com/cosmos/cosmos-sdk/x/distribution/keeper"
	dtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	stypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/piplabs/story/client/app/keepers"
	minttypes "github.com/piplabs/story/client/x/mint/types"
	lerrors "github.com/piplabs/story/lib/errors"
	"github.com/piplabs/story/lib/log"
	"github.com/piplabs/story/lib/netconf"
)

// CreateUpgradeHandler returns the upgrade handler for v1.9.0.
func CreateUpgradeHandler(
	_ *module.Manager,
	_ module.Configurator,
	keepers *keepers.Keepers,
) upgradetypes.UpgradeHandler {
	return func(ctx context.Context, _ upgradetypes.Plan, vm module.VersionMap) (module.VersionMap, error) {
		if err := runFrontinusUpgrade(
			ctx,
			keepers.StakingKeeper,
			distrKeeper{keepers.DistrKeeper},
			keepers.MintKeeper,
		); err != nil {
			return vm, err
		}

		return vm, nil
	}
}

// distrKeeper adds fee pool accessors to the distribution keeper, which only
// exposes the fee pool as a collection field.
type distrKeeper struct {
	distrkeeper.Keeper
}

var _ DistributionKeeper = distrKeeper{}

func (k distrKeeper) GetFeePool(ctx context.Context) (dtypes.FeePool, error) {
	return k.FeePool.Get(ctx)
}

func (k distrKeeper) SetFeePool(ctx context.Context, feePool dtypes.FeePool) error {
	return k.FeePool.Set(ctx, feePool)
}

func runFrontinusUpgrade(
	ctx context.Context,
	sKeeper StakingKeeper,
	dKeeper DistributionKeeper,
	mKeeper MintKeeper,
) error {
	log.Info(ctx, "Start v1.9.0 upgrade")

	// Step 1: drain pending rewards + commissions, move the remaining dust to
	// the UBI pool and zero distribution state so Step 2 can rewrite
	// RewardsShares from scratch.
	if err := withdrawAllRewards(ctx, sKeeper, dKeeper); err != nil {
		return lerrors.Wrap(err, "withdraw all rewards")
	}

	// Step 2: set the new rewards multipliers, then recalc cubic RewardsShares /
	// RewardsTokens for every delegation with them. Go-forward cubic activation
	// is handled in app PreBlocker.
	stakingParams, err := updateRewardsMultipliers(ctx, sKeeper)
	if err != nil {
		return lerrors.Wrap(err, "update rewards multipliers")
	}

	if err := recalculateCubicWeights(ctx, sKeeper, dKeeper, stakingParams); err != nil {
		return lerrors.Wrap(err, "recalculate cubic weights")
	}

	// Step 3: schedule the extra emission. The base mint params are not
	// touched.
	mintParams, err := mKeeper.GetParams(ctx)
	if err != nil {
		return lerrors.Wrap(err, "get mint params")
	}

	if err := scheduleExtraEmission(ctx, mKeeper); err != nil {
		return lerrors.Wrap(err, "schedule extra emission")
	}

	// Step 4: verify invariants. Failure aborts the upgrade transactionally.
	if err := verifyUpgrade(ctx, sKeeper, dKeeper, mKeeper, mintParams); err != nil {
		return lerrors.Wrap(err, "verification failed")
	}

	log.Info(ctx, "V1.9.0 upgrade complete")

	return nil
}

// withdrawAllRewards withdraws all pending validator commissions and delegation
// rewards. After withdrawal, the fractional DecCoin dust left in
// OutstandingRewards moves to the UBI pool and the distribution state is
// zeroed (see moveRemainderToUbi).
func withdrawAllRewards(ctx context.Context, sKeeper StakingKeeper, dKeeper DistributionKeeper) error {
	log.Info(ctx, "Step 1: Withdrawing all rewards and commissions...")

	validators, err := sKeeper.GetAllValidators(ctx)
	if err != nil {
		return lerrors.Wrap(err, "get all validators")
	}

	for _, val := range validators {
		valAddr, err := sdk.ValAddressFromBech32(val.OperatorAddress)
		if err != nil {
			return lerrors.Wrap(err, "parse validator address", "addr", val.OperatorAddress)
		}

		// Withdraw commission (may be zero).
		if _, err := dKeeper.WithdrawValidatorCommission(ctx, valAddr); errors.Is(err, dtypes.ErrNoValidatorCommission) {
			// no commission to withdraw
		} else if err != nil {
			return lerrors.Wrap(err, "withdraw commission", "validator", val.OperatorAddress)
		}

		dels, err := sKeeper.GetValidatorDelegations(ctx, valAddr)
		if err != nil {
			return lerrors.Wrap(err, "get delegations", "validator", val.OperatorAddress)
		}

		for _, del := range dels {
			delAddr, err := sdk.AccAddressFromBech32(del.DelegatorAddress)
			if err != nil {
				return lerrors.Wrap(err, "parse delegator address", "addr", del.DelegatorAddress)
			}

			if _, err := dKeeper.WithdrawDelegationRewards(ctx, delAddr, valAddr); err != nil {
				return lerrors.Wrap(err, "withdraw delegation rewards",
					"delegator", del.DelegatorAddress, "validator", val.OperatorAddress)
			}
		}
	}

	if err := moveRemainderToUbi(ctx, dKeeper, validators); err != nil {
		return err
	}

	log.Info(ctx, "Step 1 complete: All rewards withdrawn, distribution state cleaned")

	return nil
}

// moveRemainderToUbi moves what is left in each validator's outstanding rewards
// to the UBI pool, as AfterValidatorRemoved does, then zeroes the outstanding
// rewards, the accumulated commission and the current-period rewards. The
// commission and the current-period rewards are part of outstanding, so they
// are not added again.
func moveRemainderToUbi(ctx context.Context, dKeeper DistributionKeeper, validators []stypes.Validator) error {
	feePool, err := dKeeper.GetFeePool(ctx)
	if err != nil {
		return lerrors.Wrap(err, "get fee pool")
	}

	for _, val := range validators {
		valAddr, err := sdk.ValAddressFromBech32(val.OperatorAddress)
		if err != nil {
			return lerrors.Wrap(err, "parse validator address for distribution cleanup")
		}

		outstanding, err := dKeeper.GetValidatorOutstandingRewards(ctx, valAddr)
		if err != nil {
			return lerrors.Wrap(err, "get outstanding rewards", "validator", val.OperatorAddress)
		}
		feePool.Ubi = feePool.Ubi.Add(outstanding.Rewards...)

		current, err := dKeeper.GetValidatorCurrentRewards(ctx, valAddr)
		if err != nil {
			return lerrors.Wrap(err, "get current rewards", "validator", val.OperatorAddress)
		}
		if !current.Rewards.IsZero() {
			current.Rewards = sdk.DecCoins{}
			if err := dKeeper.SetValidatorCurrentRewards(ctx, valAddr, current); err != nil {
				return lerrors.Wrap(err, "zero current rewards", "validator", val.OperatorAddress)
			}
		}

		if err := dKeeper.SetValidatorOutstandingRewards(ctx, valAddr, dtypes.ValidatorOutstandingRewards{}); err != nil {
			return lerrors.Wrap(err, "zero outstanding rewards", "validator", val.OperatorAddress)
		}
		if err := dKeeper.SetValidatorAccumulatedCommission(ctx, valAddr, dtypes.ValidatorAccumulatedCommission{}); err != nil {
			return lerrors.Wrap(err, "zero accumulated commission", "validator", val.OperatorAddress)
		}
	}

	if err := dKeeper.SetFeePool(ctx, feePool); err != nil {
		return lerrors.Wrap(err, "set fee pool")
	}

	return nil
}

// updateRewardsMultipliers stores the new period and token type multipliers in
// the staking params and returns the stored params.
func updateRewardsMultipliers(ctx context.Context, sKeeper StakingKeeper) (stypes.Params, error) {
	log.Info(ctx, "Step 2: Updating rewards multipliers...")

	params, err := sKeeper.GetParams(ctx)
	if err != nil {
		return stypes.Params{}, lerrors.Wrap(err, "get staking params")
	}

	params, err = withNewRewardsMultipliers(params)
	if err != nil {
		return stypes.Params{}, err
	}

	if err := sKeeper.SetParams(ctx, params); err != nil {
		return stypes.Params{}, lerrors.Wrap(err, "set staking params")
	}

	stored, err := sKeeper.GetParams(ctx)
	if err != nil {
		return stypes.Params{}, lerrors.Wrap(err, "reload staking params")
	}
	if !stored.Equal(&params) {
		return stypes.Params{}, lerrors.New("staking params not stored as set")
	}

	return stored, nil
}

// withNewRewardsMultipliers returns params with every period multiplier set to
// NewPeriodRewardsMultiplier and the token type multipliers set to the new
// locked and unlocked values. The periods, their durations and the token types
// are kept. The input slices are not modified.
func withNewRewardsMultipliers(params stypes.Params) (stypes.Params, error) {
	if len(params.Periods) == 0 {
		return stypes.Params{}, lerrors.New("staking params have no periods")
	}

	lockedFound := false
	tokenTypes := make([]stypes.TokenTypeInfo, len(params.TokenTypes))
	for i, tt := range params.TokenTypes {
		if tt.TokenType == params.LockedTokenType {
			tt.RewardsMultiplier = NewLockedTokenMultiplier
			lockedFound = true
		} else {
			tt.RewardsMultiplier = NewUnlockedTokenMultiplier
		}
		tokenTypes[i] = tt
	}
	if !lockedFound {
		return stypes.Params{}, lerrors.New("locked token type not found in token types",
			"locked_token_type", params.LockedTokenType)
	}

	periods := make([]stypes.Period, len(params.Periods))
	for i, p := range params.Periods {
		p.RewardsMultiplier = NewPeriodRewardsMultiplier
		periods[i] = p
	}

	params.TokenTypes = tokenTypes
	params.Periods = periods

	return params, nil
}

// checkRewardsMultipliers returns an error unless params carry the new period
// and token type multipliers.
func checkRewardsMultipliers(params stypes.Params) error {
	for _, p := range params.Periods {
		if !p.RewardsMultiplier.Equal(NewPeriodRewardsMultiplier) {
			return lerrors.New("period rewards multiplier not updated",
				"period_type", p.PeriodType, "multiplier", p.RewardsMultiplier.String())
		}
	}

	for _, tt := range params.TokenTypes {
		want := NewUnlockedTokenMultiplier
		if tt.TokenType == params.LockedTokenType {
			want = NewLockedTokenMultiplier
		}
		if !tt.RewardsMultiplier.Equal(want) {
			return lerrors.New("token type rewards multiplier not updated",
				"token_type", tt.TokenType, "multiplier", tt.RewardsMultiplier.String())
		}
	}

	return nil
}

// recalculateCubicWeights recomputes RewardsShares for every period
// delegation via addressRewardsShares = tokens * stake^2 * tokenTypeMult *
// periodMult (in IP, stake being the delegator's total over all token types),
// aggregates to del/val level, and pins RewardsTokens == DelegatorRewardsShares
// (1:1). Step 1 cleared all rewards so DelegatorStartingInfo.RewardsStake
// can be reset to match.
func recalculateCubicWeights(
	ctx context.Context,
	sKeeper StakingKeeper,
	dKeeper DistributionKeeper,
	stakingParams stypes.Params,
) error {
	log.Info(ctx, "Step 2: Recalculating cubic weights...")

	validators, err := sKeeper.GetAllValidators(ctx)
	if err != nil {
		return lerrors.Wrap(err, "get all validators")
	}

	scaleDec := math.LegacyNewDecFromInt(CubicWeightScale)
	startingHeight, err := delegationStartingHeight(ctx)
	if err != nil {
		return err
	}

	stakes, err := delegatorStakes(ctx, sKeeper, validators)
	if err != nil {
		return err
	}

	for _, val := range validators {
		valAddr, err := sdk.ValAddressFromBech32(val.OperatorAddress)
		if err != nil {
			return lerrors.Wrap(err, "parse validator address")
		}

		// Fully-unbonded: TokensFromShares would degenerate (DelegatorShares==0).
		if val.DelegatorShares.IsZero() {
			log.Info(ctx, "Skip cubic recalc for fully-unbonded validator", "validator", val.OperatorAddress)
			continue
		}

		tokenTypeMult := lookupTokenTypeMultiplier(stakingParams, val.SupportTokenType)

		dels, err := sKeeper.GetValidatorDelegations(ctx, valAddr)
		if err != nil {
			return lerrors.Wrap(err, "get delegations", "validator", val.OperatorAddress)
		}

		newTotalRewardsShares := math.LegacyZeroDec()
		delAddrs := make([]sdk.AccAddress, 0, len(dels))
		delShares := make([]math.LegacyDec, 0, len(dels))

		for _, del := range dels {
			delAddr, err := sdk.AccAddressFromBech32(del.DelegatorAddress)
			if err != nil {
				return lerrors.Wrap(err, "parse delegator address")
			}

			periodDels, err := sKeeper.GetAllPeriodDelegationsByDelAndValAddr(ctx, delAddr, valAddr)
			if err != nil {
				return lerrors.Wrap(err, "get period delegations",
					"delegator", del.DelegatorAddress, "validator", val.OperatorAddress)
			}

			delRewardsShares := math.LegacyZeroDec()

			for _, pd := range periodDels {
				periodMult := lookupPeriodMultiplier(stakingParams, pd.PeriodType)

				pdTokens := val.TokensFromSharesTruncated(pd.Shares).TruncateInt()
				addrTokens := stakes.of(del.DelegatorAddress)
				pdRewardsShares := addressRewardsShares(pdTokens, addrTokens, scaleDec, tokenTypeMult, periodMult)

				pd.RewardsShares = pdRewardsShares
				if err := sKeeper.SetPeriodDelegation(ctx, delAddr, valAddr, pd); err != nil {
					return lerrors.Wrap(err, "set period delegation")
				}

				delRewardsShares = delRewardsShares.Add(pdRewardsShares)
			}

			del.RewardsShares = delRewardsShares
			if err := sKeeper.SetDelegation(ctx, del); err != nil {
				return lerrors.Wrap(err, "set delegation")
			}

			newTotalRewardsShares = newTotalRewardsShares.Add(delRewardsShares)
			delAddrs = append(delAddrs, delAddr)
			delShares = append(delShares, delRewardsShares)
		}

		val.RewardsTokens = newTotalRewardsShares
		val.DelegatorRewardsShares = newTotalRewardsShares

		if err := sKeeper.SetValidator(ctx, val); err != nil {
			return lerrors.Wrap(err, "set validator after cubic recalc")
		}

		// Re-align starting info to the new RewardsShares, converted the way
		// distribution converts them when a delegation starts. The conversion
		// rounds, so a raw RewardsShares can exceed what distribution later
		// computes as the current stake; it then cuts the stake to its integer
		// part, which is zero for a weight below one.
		for i, delAddr := range delAddrs {
			startingInfo, err := dKeeper.GetDelegatorStartingInfo(ctx, valAddr, delAddr)
			if err != nil {
				return lerrors.Wrap(err, "get starting info")
			}
			startingInfo.RewardsStake = val.RewardsTokensFromRewardsSharesTruncatedZeroSafe(delShares[i])
			// Start at H-1: the handler runs in PreBlock before block H's rewards
			// are allocated, and a starting height of H would make a withdrawal
			// later in block H return nothing for block H.
			startingInfo.Height = startingHeight
			if err := dKeeper.SetDelegatorStartingInfo(ctx, valAddr, delAddr, startingInfo); err != nil {
				return lerrors.Wrap(err, "set starting info")
			}
		}
	}

	log.Info(ctx, "Step 2 complete: Cubic weights recalculated", "validators", len(validators))

	return nil
}

// scheduleExtraEmission stores the chain's extra emission schedule, starting
// at the block time of the upgrade height with nothing minted yet.
func scheduleExtraEmission(ctx context.Context, mKeeper MintKeeper) error {
	log.Info(ctx, "Step 3: Scheduling extra emission...")

	schedule, err := newExtraEmission(sdk.UnwrapSDKContext(ctx))
	if err != nil {
		return err
	}

	if err := mKeeper.SetExtraEmission(ctx, schedule); err != nil {
		return lerrors.Wrap(err, "set extra emission")
	}

	log.Info(ctx, "Step 3 complete",
		"start_time", schedule.StartTime,
		"end_time", schedule.EndTime,
		"cap", schedule.Cap.String(),
		"per_block_ceiling", schedule.PerBlockCeiling.String())

	return nil
}

// newExtraEmission builds the schedule from ExtraEmissionByChain. The per-block
// ceiling is what the schedule releases in PerBlockCeilingSeconds, rounded up.
func newExtraEmission(sdkCtx sdk.Context) (minttypes.ExtraEmission, error) {
	cfg, ok := ExtraEmissionByChain[sdkCtx.ChainID()]
	if !ok {
		return minttypes.ExtraEmission{}, lerrors.New("no extra emission registered for chain",
			"chain_id", sdkCtx.ChainID())
	}

	startTime := sdkCtx.BlockTime().Unix()
	endTime := cfg.EndTime
	if endTime == 0 {
		endTime = startTime + cfg.Duration
	}
	if endTime <= startTime {
		return minttypes.ExtraEmission{}, lerrors.New("extra emission end time is not after the upgrade block time",
			"start_time", startTime, "end_time", endTime)
	}

	duration := math.NewInt(endTime - startTime)
	ceiling := cfg.Cap.MulRaw(PerBlockCeilingSeconds).Add(duration).SubRaw(1).Quo(duration)

	return minttypes.ExtraEmission{
		StartTime:       startTime,
		EndTime:         endTime,
		Cap:             cfg.Cap,
		PerBlockCeiling: ceiling,
		Minted:          math.ZeroInt(),
		LastBlockTime:   startTime,
	}, nil
}

// verifyUpgrade re-reads mutated state and asserts: cubic formula applied
// per period delegation; sum invariants hold (pd→del→val, 1:1 ratio between
// val.RewardsTokens and DelegatorRewardsShares); distribution state zeroed;
// mint params unchanged and the extra emission schedule stored.
func verifyUpgrade(
	ctx context.Context,
	sKeeper StakingKeeper,
	dKeeper DistributionKeeper,
	mKeeper MintKeeper,
	prevMintParams minttypes.Params,
) error {
	log.Info(ctx, "Step 4: Running verification checks...")

	// Chain must have a Frontinus entry AND we must be at exactly that height;
	// otherwise the mint module would not use the schedule we're about to
	// commit. Halt the upgrade now rather than corrupt state.
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	expectedHeight, err := netconf.GetUpgradeHeight(sdkCtx.ChainID(), netconf.Frontinus)
	if err != nil {
		return lerrors.Wrap(err, "v1.9.0 handler executed on chain without Frontinus entry in UpgradeHistories",
			"chain_id", sdkCtx.ChainID())
	}
	if expectedHeight != sdkCtx.BlockHeight() {
		return lerrors.New("v1.9.0 handler executed at unexpected height",
			"chain_id", sdkCtx.ChainID(),
			"block_height", sdkCtx.BlockHeight(),
			"expected_frontinus_height", expectedHeight)
	}

	validators, err := sKeeper.GetAllValidators(ctx)
	if err != nil {
		return lerrors.Wrap(err, "get all validators for verification")
	}

	stakingParams, err := sKeeper.GetParams(ctx)
	if err != nil {
		return lerrors.Wrap(err, "get staking params for verification")
	}
	if err := checkRewardsMultipliers(stakingParams); err != nil {
		return err
	}

	scaleDec := math.LegacyNewDecFromInt(CubicWeightScale)
	startingHeight, err := delegationStartingHeight(ctx)
	if err != nil {
		return err
	}

	stakes, err := delegatorStakes(ctx, sKeeper, validators)
	if err != nil {
		return err
	}

	for _, val := range validators {
		if val.Tokens.IsNegative() {
			return lerrors.New("negative validator tokens", "validator", val.OperatorAddress)
		}
		if val.RewardsTokens.IsNegative() {
			return lerrors.New("negative rewards tokens", "validator", val.OperatorAddress)
		}

		// Same skip rule as recalc: no per-share invariants on fully-unbonded.
		if val.DelegatorShares.IsZero() {
			continue
		}

		valAddr, err := sdk.ValAddressFromBech32(val.OperatorAddress)
		if err != nil {
			return lerrors.Wrap(err, "parse validator address")
		}

		outstanding, err := dKeeper.GetValidatorOutstandingRewards(ctx, valAddr)
		if err != nil {
			return lerrors.Wrap(err, "get outstanding rewards for verify",
				"validator", val.OperatorAddress)
		}
		if !outstanding.Rewards.IsZero() {
			return lerrors.New("outstanding rewards not zeroed after withdraw",
				"validator", val.OperatorAddress, "outstanding", outstanding.Rewards.String())
		}

		commission, err := dKeeper.GetValidatorAccumulatedCommission(ctx, valAddr)
		if err != nil {
			return lerrors.Wrap(err, "get accumulated commission for verify",
				"validator", val.OperatorAddress)
		}
		if !commission.Commission.IsZero() {
			return lerrors.New("accumulated commission not zeroed after withdraw",
				"validator", val.OperatorAddress, "commission", commission.Commission.String())
		}

		dels, err := sKeeper.GetValidatorDelegations(ctx, valAddr)
		if err != nil {
			return lerrors.Wrap(err, "get delegations for verification")
		}

		sumRewardsShares := math.LegacyZeroDec()
		for _, del := range dels {
			if del.RewardsShares.IsNegative() {
				return lerrors.New("negative delegation RewardsShares",
					"delegator", del.DelegatorAddress, "validator", val.OperatorAddress)
			}
			sumRewardsShares = sumRewardsShares.Add(del.RewardsShares)
		}

		if !sumRewardsShares.Equal(val.DelegatorRewardsShares) {
			return lerrors.New(
				fmt.Sprintf("rewards shares mismatch: sum=%s, validator=%s",
					sumRewardsShares, val.DelegatorRewardsShares),
				"validator", val.OperatorAddress,
			)
		}

		if !val.RewardsTokens.Equal(val.DelegatorRewardsShares) {
			return lerrors.New(
				fmt.Sprintf("1:1 ratio violated: RewardsTokens=%s, DelegatorRewardsShares=%s",
					val.RewardsTokens, val.DelegatorRewardsShares),
				"validator", val.OperatorAddress,
			)
		}

		tokenTypeMult := lookupTokenTypeMultiplier(stakingParams, val.SupportTokenType)

		for _, del := range dels {
			delAddr, err := sdk.AccAddressFromBech32(del.DelegatorAddress)
			if err != nil {
				return lerrors.Wrap(err, "parse delegator address for cubic verify")
			}

			periodDels, err := sKeeper.GetAllPeriodDelegationsByDelAndValAddr(ctx, delAddr, valAddr)
			if err != nil {
				return lerrors.Wrap(err, "get period delegations for cubic verify")
			}

			sumPdRewardsShares := math.LegacyZeroDec()

			for _, pd := range periodDels {
				periodMult := lookupPeriodMultiplier(stakingParams, pd.PeriodType)

				pdTokens := val.TokensFromSharesTruncated(pd.Shares).TruncateInt()
				addrTokens := stakes.of(del.DelegatorAddress)
				expectedRS := addressRewardsShares(pdTokens, addrTokens, scaleDec, tokenTypeMult, periodMult)

				if !expectedRS.Equal(pd.RewardsShares) {
					return lerrors.New(
						fmt.Sprintf("period_delegation cubic weight mismatch: expected=%s, actual=%s",
							expectedRS, pd.RewardsShares),
						"delegator", del.DelegatorAddress,
						"validator", val.OperatorAddress,
						"period_delegation_id", pd.PeriodDelegationId,
					)
				}

				sumPdRewardsShares = sumPdRewardsShares.Add(pd.RewardsShares)
			}

			if !del.RewardsShares.Equal(sumPdRewardsShares) {
				return lerrors.New(
					fmt.Sprintf("delegation RewardsShares mismatch: del=%s, sum(pd)=%s",
						del.RewardsShares, sumPdRewardsShares),
					"delegator", del.DelegatorAddress,
					"validator", val.OperatorAddress,
				)
			}

			startingInfo, err := dKeeper.GetDelegatorStartingInfo(ctx, valAddr, delAddr)
			if err != nil {
				return lerrors.Wrap(err, "get starting info for verify",
					"delegator", del.DelegatorAddress, "validator", val.OperatorAddress)
			}
			if startingInfo.Height != startingHeight {
				return lerrors.New("startingInfo.Height not reset to H-1",
					"delegator", del.DelegatorAddress, "validator", val.OperatorAddress,
					"height", startingInfo.Height, "expected", startingHeight)
			}
			wantStake := val.RewardsTokensFromRewardsSharesTruncatedZeroSafe(del.RewardsShares)
			if !startingInfo.RewardsStake.Equal(wantStake) {
				return lerrors.New(
					fmt.Sprintf("startingInfo.RewardsStake mismatch: startingInfo=%s, expected=%s",
						startingInfo.RewardsStake, wantStake),
					"delegator", del.DelegatorAddress,
					"validator", val.OperatorAddress,
				)
			}
		}
	}

	mintParams, err := mKeeper.GetParams(ctx)
	if err != nil {
		return lerrors.Wrap(err, "get mint params for verification")
	}
	if mintParams.MintDenom != prevMintParams.MintDenom || mintParams.BlocksPerYear != prevMintParams.BlocksPerYear ||
		!mintParams.InflationsPerYear.Equal(prevMintParams.InflationsPerYear) {
		return lerrors.New("mint params changed by the upgrade",
			"before", prevMintParams.String(), "after", mintParams.String())
	}

	expected, err := newExtraEmission(sdkCtx)
	if err != nil {
		return err
	}
	schedule, found, err := mKeeper.GetExtraEmission(ctx)
	if err != nil {
		return lerrors.Wrap(err, "get extra emission for verification")
	}
	if !found {
		return lerrors.New("extra emission not stored")
	}
	if schedule.StartTime != expected.StartTime || schedule.EndTime != expected.EndTime ||
		!schedule.Cap.Equal(expected.Cap) || !schedule.PerBlockCeiling.Equal(expected.PerBlockCeiling) ||
		!schedule.Minted.IsZero() || schedule.LastBlockTime != expected.LastBlockTime {
		return lerrors.New("extra emission schedule mismatch",
			"start_time", schedule.StartTime, "end_time", schedule.EndTime,
			"cap", schedule.Cap.String(), "per_block_ceiling", schedule.PerBlockCeiling.String(),
			"minted", schedule.Minted.String(), "last_block_time", schedule.LastBlockTime)
	}

	log.Info(ctx, "Step 4 complete: All upgrade invariants verified")

	return nil
}

// delegationStartingHeight returns H-1, the starting height the handler gives
// every delegation it re-initializes at the upgrade height H.
func delegationStartingHeight(ctx context.Context) (uint64, error) {
	height := sdk.UnwrapSDKContext(ctx).BlockHeight()
	if height < 1 {
		return 0, lerrors.New("upgrade height must be positive", "height", height)
	}

	return uint64(height - 1), nil //nolint:gosec // height >= 1 checked above
}

// addressRewardsShares applies the cubic formula to a delegator's whole
// stake over all token types:
//
//	(pdTokens / scale) * (addrTokens / scale)^2 * tokenTypeMult * periodMult
//
// so, with equal multipliers, a delegator's period delegations sum to
// (addrTokens / scale)^3 * mult however the stake is split. The operation order mirrors the staking
// keeper's CalculateAddressRewardsTokenAmount exactly: LegacyDec rounds after
// every Mul, so another order can differ by 1e-18 from what the queue
// computes for the same delegation and make it rewrite the delegation.
func addressRewardsShares(
	pdTokens math.Int,
	addrTokens math.Int,
	scaleDec math.LegacyDec,
	tokenTypeMult math.LegacyDec,
	periodMult math.LegacyDec,
) math.LegacyDec {
	pdIP := math.LegacyNewDecFromInt(pdTokens).Quo(scaleDec)
	addrIP := math.LegacyNewDecFromInt(addrTokens).Quo(scaleDec)

	return pdIP.Mul(addrIP).Mul(addrIP).Mul(tokenTypeMult.Mul(periodMult))
}

// stakeTotals holds each delegator's stake over all token types.
type stakeTotals map[string]math.Int

func (t stakeTotals) of(delegator string) math.Int {
	if stake, ok := t[delegator]; ok {
		return stake
	}

	return math.ZeroInt()
}

// delegatorStakes sums every period delegation's tokens per delegator over
// all validators, whatever their token type, the way the staking keeper's
// rewards weight queue does, so the weights the handler writes are the ones the queue would.
func delegatorStakes(ctx context.Context, sKeeper StakingKeeper, validators []stypes.Validator) (stakeTotals, error) {
	stakes := make(stakeTotals)
	for _, val := range validators {
		if val.DelegatorShares.IsZero() {
			continue
		}

		valAddr, err := sdk.ValAddressFromBech32(val.OperatorAddress)
		if err != nil {
			return nil, lerrors.Wrap(err, "parse validator address")
		}

		dels, err := sKeeper.GetValidatorDelegations(ctx, valAddr)
		if err != nil {
			return nil, lerrors.Wrap(err, "get delegations", "validator", val.OperatorAddress)
		}

		for _, del := range dels {
			delAddr, err := sdk.AccAddressFromBech32(del.DelegatorAddress)
			if err != nil {
				return nil, lerrors.Wrap(err, "parse delegator address")
			}

			periodDels, err := sKeeper.GetAllPeriodDelegationsByDelAndValAddr(ctx, delAddr, valAddr)
			if err != nil {
				return nil, lerrors.Wrap(err, "get period delegations",
					"delegator", del.DelegatorAddress, "validator", val.OperatorAddress)
			}

			for _, pd := range periodDels {
				stakes[del.DelegatorAddress] = stakes.of(del.DelegatorAddress).Add(val.TokensFromSharesTruncated(pd.Shares).TruncateInt())
			}
		}
	}

	return stakes, nil
}

func lookupTokenTypeMultiplier(params stypes.Params, tokenType int32) math.LegacyDec {
	for _, tt := range params.TokenTypes {
		if tt.TokenType == tokenType {
			return tt.RewardsMultiplier
		}
	}
	return math.LegacyOneDec()
}

func lookupPeriodMultiplier(params stypes.Params, periodType int32) math.LegacyDec {
	for _, p := range params.Periods {
		if p.PeriodType == periodType {
			return p.RewardsMultiplier
		}
	}
	return math.LegacyOneDec()
}
