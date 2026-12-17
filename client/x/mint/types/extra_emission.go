package types

import (
	"cosmossdk.io/math"

	"github.com/piplabs/story/lib/errors"
)

// ExtraEmission is a temporary issuance minted on top of the base per-block
// mint. Times are unix seconds of block time; amounts are in the mint denom.
//
// The extra minted in a block is the smallest of:
//   - the release rate Cap / (EndTime - StartTime) times the seconds since the
//     previous block (LastBlockTime);
//   - PerBlockCeiling;
//   - the time-based release limit Released(t) minus what was already minted,
//     where Released grows linearly from 0 at StartTime to Cap at EndTime;
//   - the cumulative budget Cap minus what was already minted.
//
// Paying by elapsed time with a ceiling means time lost to a halt or slow blocks
// is not caught up later. Nothing is minted for a block whose time is outside
// [StartTime, EndTime), and what was not minted by EndTime never is.
type ExtraEmission struct {
	StartTime       int64
	EndTime         int64
	Cap             math.Int
	PerBlockCeiling math.Int
	Minted          math.Int
	LastBlockTime   int64
}

// Validate checks that the schedule is well formed.
func (e ExtraEmission) Validate() error {
	if e.StartTime <= 0 {
		return errors.New("extra emission start time must be positive", "start_time", e.StartTime)
	}
	if e.EndTime <= e.StartTime {
		return errors.New("extra emission end time must be after start time",
			"start_time", e.StartTime, "end_time", e.EndTime)
	}
	if e.Cap.IsNil() || e.Cap.IsNegative() {
		return errors.New("extra emission cap must not be negative")
	}
	if e.PerBlockCeiling.IsNil() || e.PerBlockCeiling.IsNegative() {
		return errors.New("extra emission per-block ceiling must not be negative")
	}
	if e.Minted.IsNil() || e.Minted.IsNegative() {
		return errors.New("extra emission minted must not be negative")
	}
	if e.LastBlockTime < e.StartTime {
		return errors.New("extra emission last block time is before start time",
			"start_time", e.StartTime, "last_block_time", e.LastBlockTime)
	}
	if e.Minted.GT(e.Cap) {
		return errors.New("extra emission minted exceeds cap",
			"minted", e.Minted.String(), "cap", e.Cap.String())
	}

	return nil
}

// Released returns the time-based release limit at blockTime.
func (e ExtraEmission) Released(blockTime int64) math.Int {
	switch {
	case blockTime <= e.StartTime:
		return math.ZeroInt()
	case blockTime >= e.EndTime:
		return e.Cap
	default:
		elapsed := math.NewInt(blockTime - e.StartTime)
		duration := math.NewInt(e.EndTime - e.StartTime)

		return e.Cap.Mul(elapsed).Quo(duration)
	}
}

// Remaining returns the part of the cap that has not been minted.
func (e ExtraEmission) Remaining() math.Int {
	return math.MaxInt(e.Cap.Sub(e.Minted), math.ZeroInt())
}

// Active reports whether a block at blockTime can mint extra.
func (e ExtraEmission) Active(blockTime int64) bool {
	return blockTime >= e.StartTime && blockTime < e.EndTime && e.Remaining().IsPositive()
}

// NextAmount returns the extra to mint in a block at blockTime.
func (e ExtraEmission) NextAmount(blockTime int64) math.Int {
	if !e.Active(blockTime) {
		return math.ZeroInt()
	}

	elapsed := blockTime - e.LastBlockTime
	if elapsed <= 0 {
		return math.ZeroInt()
	}
	byTime := e.Cap.MulRaw(elapsed).QuoRaw(e.EndTime - e.StartTime)

	due := e.Released(blockTime).Sub(e.Minted)
	if !due.IsPositive() {
		return math.ZeroInt()
	}

	return math.MinInt(math.MinInt(byTime, e.PerBlockCeiling), math.MinInt(due, e.Remaining()))
}
