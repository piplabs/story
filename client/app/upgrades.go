package app

import (
	"fmt"

	storetypes "cosmossdk.io/store/types"
	upgradetypes "cosmossdk.io/x/upgrade/types"

	"github.com/cosmos/cosmos-sdk/baseapp"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/piplabs/story/client/app/upgrades"
	"github.com/piplabs/story/client/app/upgrades/frontinus"
	"github.com/piplabs/story/client/app/upgrades/horace"
	"github.com/piplabs/story/client/app/upgrades/polybius"
	"github.com/piplabs/story/client/app/upgrades/terence"
	"github.com/piplabs/story/client/app/upgrades/v_1_2_0"
	"github.com/piplabs/story/client/app/upgrades/v_1_8_1"
	"github.com/piplabs/story/client/app/upgrades/virgil"
	"github.com/piplabs/story/lib/errors"
	"github.com/piplabs/story/lib/netconf"
)

var (
	// Upgrades defines the upgrade handlers and store loaders for the application.
	// New upgrades should be added to this slice after they are implemented.
	Upgrades = []upgrades.Upgrade{
		virgil.Upgrade,
		v_1_2_0.Upgrade,
		polybius.Upgrade,
		terence.Upgrade,
		horace.Upgrade,
		v_1_8_1.Upgrade,
		frontinus.Upgrade,
	}
	// Forks are for hard forks that breaks backward compatibility.
	Forks = []upgrades.Fork{
		virgil.Fork,
		v_1_2_0.Fork,
		polybius.Fork,
		terence.Fork,
		horace.Fork,
		v_1_8_1.Fork,
		frontinus.Fork,
	}
)

type StoreUpgradesMap map[int64]storetypes.StoreUpgrades

func (a *App) setupUpgradeHandlers() {
	for _, upgrade := range Upgrades {
		a.Keepers.UpgradeKeeper.SetUpgradeHandler(
			upgrade.UpgradeName,
			upgrade.CreateUpgradeHandler(a.ModuleManager, a.Configurator(), &a.Keepers),
		)
	}
}

// setUpgradeStoreLoaders sets custom store loaders to customize the rootMultiStore initialization for software upgrades.
func (a *App) setupUpgradeStoreLoaders() {
	upgradeHistory, err := netconf.GetUpgradeHistory(a.ChainID())
	if err != nil {
		panic(errors.Wrap(err, "failed to get upgrade history"))
	}

	storeUpgradesMap := make(StoreUpgradesMap)

	for name, height := range upgradeHistory {
		if a.Keepers.UpgradeKeeper.IsSkipHeight(height) {
			continue
		}

		for _, upgrade := range Upgrades {
			if name == upgrade.UpgradeName {
				storeUpgradesMap[height] = upgrade.StoreUpgrades
			}
		}
	}

	a.SetStoreLoader(UpgradeStoreLoader(storeUpgradesMap))
}

// UpgradeStoreLoader returns store loader including all upgrades.
func UpgradeStoreLoader(storeUpgradesMap StoreUpgradesMap) baseapp.StoreLoader {
	return func(ms storetypes.CommitMultiStore) error {
		if storeUpgrades, ok := storeUpgradesMap[ms.LastCommitID().Version+1]; ok {
			if len(storeUpgrades.Renamed) > 0 || len(storeUpgrades.Deleted) > 0 || len(storeUpgrades.Added) > 0 {
				return ms.LoadLatestVersionAndUpgrade(&storeUpgrades)
			}
		}

		return baseapp.DefaultStoreLoader(ms)
	}
}

// ScheduleForkUpgrade executes any necessary fork logic for based upon the current block height. It sets an upgrade
// plan once the chain reaches the pre-defined upgrade height.
//
// CONTRACT: for this logic to work properly it is required to:
//  1. Release a non-breaking patch version so that the chain can set the scheduled upgrade plan at upgrade-height.
//  2. Release the software defined in the upgrade-info.
func (a *App) scheduleForkUpgrade(ctx sdk.Context) {
	currentBlockHeight := ctx.BlockHeight()

	for _, fork := range Forks {
		upgradeHeight, ok := GetUpgradeHeight(ctx, fork.UpgradeName, fork.UpgradeHeight)
		if !ok {
			continue
		}

		if currentBlockHeight == upgradeHeight {
			upgradePlan := upgradetypes.Plan{
				Height: currentBlockHeight,
				Name:   fork.UpgradeName,
				Info:   fork.UpgradeInfo,
			}

			// schedule the upgrade plan to the current block height, effectively performing
			// a hard fork that uses the upgrade handler to manage the migration.
			if err := a.Keepers.UpgradeKeeper.ScheduleUpgrade(ctx, upgradePlan); err != nil {
				panic(
					//nolint:errorlint // use "%v" to obfuscate the underlying error
					fmt.Errorf(
						"hard fork: failed to schedule upgrade %s during BeginBlock at height %d: %v",
						upgradePlan.Name,
						ctx.BlockHeight(),
						err,
					),
				)
			}
		}
	}
}

// GetUpgradeHeight returns the upgrade height for a given upgrade name,
// or the static fallback height if no dynamic resolution exists.
// If the upgrade is not applicable for this chain, it returns (0, false).
func GetUpgradeHeight(ctx sdk.Context, upgradeName string, fallbackHeight int64) (int64, bool) {
	switch upgradeName {
	case virgil.UpgradeName:
		return virgil.GetUpgradeHeight(ctx.ChainID())

	case v_1_2_0.UpgradeName:
		return v_1_2_0.GetUpgradeHeight(ctx.ChainID())

	case polybius.UpgradeName:
		return polybius.GetUpgradeHeight(ctx.ChainID())

	case netconf.Terence:
		return terence.GetUpgradeHeight(ctx)

	case netconf.Horace:
		return horace.GetUpgradeHeight(ctx)

	case netconf.V181:
		return v_1_8_1.GetUpgradeHeight(ctx)

	case netconf.Frontinus:
		return frontinus.GetUpgradeHeight(ctx)

	default:
		// no dynamic resolver → use fallback (static height)
		return fallbackHeight, true
	}
}
