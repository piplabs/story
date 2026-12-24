package keeper

import (
	"context"

	"cosmossdk.io/collections"

	"github.com/piplabs/story/client/x/mint/types"
	"github.com/piplabs/story/lib/errors"
)

// GetExtraEmission returns the extra emission schedule. found is false when no
// schedule was set, which is the case before the v1.9.0 upgrade.
func (k Keeper) GetExtraEmission(ctx context.Context) (types.ExtraEmission, bool, error) {
	startTime, err := k.ExtraEmissionStartTime.Get(ctx)
	if errors.Is(err, collections.ErrNotFound) {
		return types.ExtraEmission{}, false, nil
	} else if err != nil {
		return types.ExtraEmission{}, false, errors.Wrap(err, "get extra emission start time")
	}

	endTime, err := k.ExtraEmissionEndTime.Get(ctx)
	if err != nil {
		return types.ExtraEmission{}, false, errors.Wrap(err, "get extra emission end time")
	}
	capAmt, err := k.ExtraEmissionCap.Get(ctx)
	if err != nil {
		return types.ExtraEmission{}, false, errors.Wrap(err, "get extra emission cap")
	}
	ceiling, err := k.ExtraEmissionPerBlockCeiling.Get(ctx)
	if err != nil {
		return types.ExtraEmission{}, false, errors.Wrap(err, "get extra emission per-block ceiling")
	}
	minted, err := k.ExtraEmissionMinted.Get(ctx)
	if err != nil {
		return types.ExtraEmission{}, false, errors.Wrap(err, "get extra emission minted")
	}
	lastBlockTime, err := k.ExtraEmissionLastBlockTime.Get(ctx)
	if err != nil {
		return types.ExtraEmission{}, false, errors.Wrap(err, "get extra emission last block time")
	}

	return types.ExtraEmission{
		StartTime:       startTime,
		EndTime:         endTime,
		Cap:             capAmt,
		PerBlockCeiling: ceiling,
		Minted:          minted,
		LastBlockTime:   lastBlockTime,
	}, true, nil
}

// SetExtraEmission stores the extra emission schedule. An upgrade handler can
// also call it to lower the cap or the per-block ceiling, or set the ceiling to
// zero to pause the extra emission; it must start from the stored schedule so
// Minted and LastBlockTime are kept.
func (k Keeper) SetExtraEmission(ctx context.Context, e types.ExtraEmission) error {
	if err := e.Validate(); err != nil {
		return err
	}

	if err := k.ExtraEmissionStartTime.Set(ctx, e.StartTime); err != nil {
		return errors.Wrap(err, "set extra emission start time")
	}
	if err := k.ExtraEmissionEndTime.Set(ctx, e.EndTime); err != nil {
		return errors.Wrap(err, "set extra emission end time")
	}
	if err := k.ExtraEmissionCap.Set(ctx, e.Cap); err != nil {
		return errors.Wrap(err, "set extra emission cap")
	}
	if err := k.ExtraEmissionPerBlockCeiling.Set(ctx, e.PerBlockCeiling); err != nil {
		return errors.Wrap(err, "set extra emission per-block ceiling")
	}
	if err := k.ExtraEmissionMinted.Set(ctx, e.Minted); err != nil {
		return errors.Wrap(err, "set extra emission minted")
	}
	if err := k.ExtraEmissionLastBlockTime.Set(ctx, e.LastBlockTime); err != nil {
		return errors.Wrap(err, "set extra emission last block time")
	}

	return nil
}
