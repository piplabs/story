package server

import (
	"net/http"

	"cosmossdk.io/math"

	"github.com/piplabs/story/client/server/utils"
	"github.com/piplabs/story/client/x/mint/keeper"
	minttypes "github.com/piplabs/story/client/x/mint/types"
	"github.com/piplabs/story/lib/errors"
)

func (s *Server) initMintRoute() {
	s.httpMux.HandleFunc("/mint/params", utils.SimpleWrap(s.aminoCodec, s.GetMintParams))
	s.httpMux.HandleFunc("/mint/extra_emission", utils.SimpleWrap(s.aminoCodec, s.GetMintExtraEmission))
}

// GetMintParams queries params of the mint module.
func (s *Server) GetMintParams(r *http.Request) (resp any, err error) {
	queryContext, err := s.createQueryContextByHeader(r)
	if err != nil {
		return nil, err
	}

	queryResp, err := keeper.NewQuerier(s.store.GetMintKeeper()).Params(queryContext, &minttypes.QueryParamsRequest{})
	if err != nil {
		return nil, err
	}

	return queryResp, nil
}

// ExtraEmissionResponse reports the base mint and the extra emission schedule.
type ExtraEmissionResponse struct {
	BasePerBlock    math.Int `json:"base_per_block"`
	StartTime       int64    `json:"start_time"`
	EndTime         int64    `json:"end_time"`
	Cap             math.Int `json:"cap"`
	PerBlockCeiling math.Int `json:"per_block_ceiling"`
	CumulativeExtra math.Int `json:"cumulative_extra"`
	RemainingExtra  math.Int `json:"remaining_extra"`
}

// GetMintExtraEmission queries the extra emission schedule of the mint module.
func (s *Server) GetMintExtraEmission(r *http.Request) (resp any, err error) {
	queryContext, err := s.createQueryContextByHeader(r)
	if err != nil {
		return nil, err
	}

	mintKeeper := s.store.GetMintKeeper()

	params, err := mintKeeper.GetParams(queryContext)
	if err != nil {
		return nil, err
	}

	schedule, found, err := mintKeeper.GetExtraEmission(queryContext)
	if err != nil {
		return nil, err
	} else if !found {
		return nil, errors.New("extra emission not scheduled")
	}

	return ExtraEmissionResponse{
		BasePerBlock:    minttypes.DefaultInflationCalculationFn(queryContext, params, math.LegacyZeroDec()).TruncateInt(),
		StartTime:       schedule.StartTime,
		EndTime:         schedule.EndTime,
		Cap:             schedule.Cap,
		PerBlockCeiling: schedule.PerBlockCeiling,
		CumulativeExtra: schedule.Minted,
		RemainingExtra:  schedule.Remaining(),
	}, nil
}
