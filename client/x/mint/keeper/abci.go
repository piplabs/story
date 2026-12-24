package keeper

import (
	"context"
	"strconv"

	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/telemetry"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/piplabs/story/client/x/mint/types"
	"github.com/piplabs/story/lib/errors"
	"github.com/piplabs/story/lib/log"
	"github.com/piplabs/story/lib/netconf"
)

// BeginBlocker mints new tokens for the previous block.
//
// The base amount comes from the `ic` callback on every block. From the v1.9.0
// upgrade height on, the extra emission scheduled by the upgrade is added on
// top of it (see mintExtraEmission).
func (k Keeper) BeginBlocker(ctx context.Context, ic types.InflationCalculationFn) error {
	defer telemetry.ModuleMeasureSince(types.ModuleName, telemetry.Now(), telemetry.MetricKeyBeginBlocker)

	singularityHeight, err := k.stakingKeeper.GetSingularityHeight(ctx)
	if err != nil {
		return err
	}

	sdkCtx := sdk.UnwrapSDKContext(ctx)
	if sdkCtx.BlockHeight() < int64(singularityHeight) {
		log.Debug(ctx, "Skip minting during singularity")
		return nil
	}

	params, err := k.GetParams(ctx)
	if err != nil {
		return err
	}

	// mint coins, update supply
	baseAmt := ic(ctx, params, math.LegacyNewDec(0)).TruncateInt() // NOTE: bondedRatio is not used in current implementation.

	extraAmt, err := k.mintExtraEmission(sdkCtx, baseAmt)
	if err != nil {
		return err
	}

	mintedCoin := sdk.NewCoin(params.MintDenom, baseAmt.Add(extraAmt))
	mintedCoins := sdk.NewCoins(mintedCoin)

	if err := k.MintCoins(ctx, mintedCoins); err != nil {
		return err
	}

	// send the minted coins to the fee collector account
	if err := k.AddCollectedFees(ctx, mintedCoins); err != nil {
		return err
	}

	if mintedCoin.Amount.IsInt64() {
		defer telemetry.ModuleSetGauge(types.ModuleName, float32(mintedCoin.Amount.Int64()), "minted_tokens")
	}

	sdkCtx.EventManager().EmitEvent(
		sdk.NewEvent(
			types.EventTypeMint,
			sdk.NewAttribute(sdk.AttributeKeyAmount, mintedCoin.Amount.String()),
		),
	)

	return nil
}

// mintExtraEmission returns the extra amount to mint in this block, records it
// in the cumulative total and emits an extra emission event. It returns zero
// before the v1.9.0 upgrade height, and also after it when no schedule is
// stored, so a missing schedule never authorizes extra issuance.
func (k Keeper) mintExtraEmission(sdkCtx sdk.Context, baseAmt math.Int) (math.Int, error) {
	if isFrontinus, _ := netconf.IsFrontinus(sdkCtx.ChainID(), sdkCtx.BlockHeight()); !isFrontinus {
		return math.ZeroInt(), nil
	}

	schedule, found, err := k.GetExtraEmission(sdkCtx)
	if err != nil {
		return math.Int{}, err
	} else if !found {
		log.Error(sdkCtx, "Extra emission schedule not found, minting base only", nil)
		return math.ZeroInt(), nil
	}

	blockTime := sdkCtx.BlockTime().Unix()
	extraAmt := schedule.NextAmount(blockTime)

	if extraAmt.IsPositive() {
		schedule.Minted = schedule.Minted.Add(extraAmt)
		if err := k.ExtraEmissionMinted.Set(sdkCtx, schedule.Minted); err != nil {
			return math.Int{}, errors.Wrap(err, "set extra emission minted")
		}
	}
	if blockTime > schedule.LastBlockTime && blockTime < schedule.EndTime {
		if err := k.ExtraEmissionLastBlockTime.Set(sdkCtx, blockTime); err != nil {
			return math.Int{}, errors.Wrap(err, "set extra emission last block time")
		}
	}

	sdkCtx.EventManager().EmitEvent(
		sdk.NewEvent(
			types.EventTypeExtraEmission,
			sdk.NewAttribute(types.AttributeKeyBase, baseAmt.String()),
			sdk.NewAttribute(types.AttributeKeyExtra, extraAmt.String()),
			sdk.NewAttribute(types.AttributeKeyCumulativeExtra, schedule.Minted.String()),
			sdk.NewAttribute(types.AttributeKeyRemainingExtra, schedule.Remaining().String()),
			sdk.NewAttribute(types.AttributeKeyEndTime, strconv.FormatInt(schedule.EndTime, 10)),
		),
	)

	return extraAmt, nil
}
