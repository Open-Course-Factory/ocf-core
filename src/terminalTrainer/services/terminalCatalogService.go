package services

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	configRepositories "soli/formations/src/configuration/repositories"
	"soli/formations/src/payment/catalog"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/utils"
)

// terminalCatalogService owns the distribution/size/feature catalog concern
// (Phase 4 composed sessions): the size and feature catalog reads — each with
// its own 60s TTL cache — and the session-options computation that intersects
// those catalogs with a plan and a distribution.
//
// It was carved out of terminalTrainerService to shrink that god object;
// terminalTrainerService embeds a *terminalCatalogService and delegates the
// relevant interface methods to it.
//
// Distribution reads go through the shared terminalProxyClient. The size and
// feature reads issue their own tt-backend GET using the connection settings
// passed in at construction, so the catalog owns the full read+cache path.
type terminalCatalogService struct {
	proxy      *terminalProxyClient
	baseURL    string
	apiVersion string
	adminKey   string
	features   configRepositories.FeatureRepository

	catalogSizesCache        []dto.TTSize
	catalogSizesCacheTime    time.Time
	catalogSizesMu           sync.RWMutex
	catalogFeaturesCache     []dto.TTFeature
	catalogFeaturesCacheTime time.Time
	catalogFeaturesMu        sync.RWMutex
}

// newTerminalCatalogService returns a catalog service reading from tt-backend
// through the supplied proxy (distributions) and connection settings (sizes,
// features). The proxy is shared with the facade so both reuse the same HTTP
// configuration.
func newTerminalCatalogService(proxy *terminalProxyClient, baseURL, apiVersion, adminKey string, features configRepositories.FeatureRepository) *terminalCatalogService {
	return &terminalCatalogService{
		proxy:      proxy,
		baseURL:    baseURL,
		apiVersion: apiVersion,
		adminKey:   adminKey,
		features:   features,
	}
}

// ==========================================
// Composed Session (Phase 4)
// ==========================================

const catalogCacheTTL = 60 * time.Second

// featurePlanMapping maps feature keys to plan predicates. Each predicate
// dereferences the plan, so callers must treat a nil plan as "no entitlement
// resolved" and refuse the feature rather than consult the predicate —
// InjectEffectivePlan stores result.Plan verbatim, and that can be nil on an
// otherwise valid result.
//
// Persistence is intentionally NOT in this map: the persistent-vs-ephemeral
// choice is surfaced as a persistence_mode radio (in TerminalAdvancedOptions),
// not as a "feature" chip in the SessionComposer. It is gated upstream by
// resolvePersistenceMode reading plan.DataPersistenceEnabled (SSOT).
var featurePlanMapping = map[string]func(*paymentModels.SubscriptionPlan) bool{
	"network": func(p *paymentModels.SubscriptionPlan) bool { return p.NetworkAccessEnabled },
	// No plan offers it: a server-trial lab run gets it after the plan check
	// (dto.CreateComposedSessionInput.InboundOnly).
	inboundFeatureKey: func(*paymentModels.SubscriptionPlan) bool { return false },
}

// inboundFeatureKey is tt-backend's feature of a NIC reachable through exposed
// ports that opens no connection.
const inboundFeatureKey = "inbound"

// ==========================================
// Curation: what a person may be offered
// ==========================================

// Which distributions are withheld is deployment policy, not a constant.
//
// The names live in tt-backend's instances table and in scenario content
// (`challenge-deb` appears in challenges/linux-rogueLite/index.json), neither
// of which ocf-core owns or validates. A literal here would be coupled to both
// through a bare string: rename the image and the code silently stops matching,
// which is the drift this service exists to avoid. And the list is not the same
// everywhere — `alpine-xs` is leftover data in one database, not a fact about
// the product.
//
// So the code supplies the mechanism and the deployment supplies the list. An
// unset setting hides nothing, which fails visibly — an uncurated image shows
// up in the picker — rather than silently matching the wrong name.

// Why features are NOT curated here, unlike distributions:
//
// session-options is consumed for more than the chip list. `network` drives the
// launcher's network toggle, whose visibility is derived from that entry being
// present and allowed; and `effects` must stay present and allowed or every
// scenario carrying a banner becomes unlaunchable — the always_available
// regression fixed in 0.46.0. Dropping either from the payload re-breaks a
// dedicated control or a whole feature.
//
// So which features are offered as *chips* is a rendering decision and stays
// with the component that renders them. It is not duplicated here.

// UnlistedDistributionsKey is the setting an administrator edits to curate the
// picker. It holds a comma-separated list of distribution names.
const UnlistedDistributionsKey = "terminals.unlisted_distributions"

// unlistedDistributions returns the names to withhold from the picker, as the
// administrator set them. Absent or empty means withhold nothing.
func (c *terminalCatalogService) unlistedDistributions() map[string]bool {
	if c.features == nil {
		return nil
	}
	setting, err := c.features.GetFeatureByKey(UnlistedDistributionsKey)
	if err != nil || setting == nil {
		return nil
	}
	return ParseDistributionNames(strings.Split(setting.Value, ","))
}

// SetWithheldDistributions replaces the withheld set.
//
// Takes names rather than a free-text string so the caller cannot store a value
// the reader will not understand: the join happens here, next to the split.
// Blanks are dropped, so an empty list stores an empty value and withholds
// nothing — which is a real choice, not a mistake.
func (c *terminalCatalogService) SetWithheldDistributions(names []string) error {
	if c.features == nil {
		return fmt.Errorf("no settings store configured")
	}

	cleaned := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		trimmed := strings.TrimSpace(n)
		if trimmed == "" || seen[strings.ToLower(trimmed)] {
			continue
		}
		seen[strings.ToLower(trimmed)] = true
		cleaned = append(cleaned, trimmed)
	}

	return c.features.UpdateFeatureValue(UnlistedDistributionsKey, strings.Join(cleaned, ","))
}

// ParseDistributionNames normalizes a list of names into a lookup set,
// discarding blanks so a trailing comma or a stray space cannot hide a
// distribution called "". Exported for testing.
func ParseDistributionNames(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		if trimmed := strings.TrimSpace(n); trimmed != "" {
			set[strings.ToLower(trimmed)] = true
		}
	}
	return set
}

// GetOfferedDistributions returns the distributions a person may pick.
//
// tt-backend answers with every instance config it can run; deciding which of
// those are *offered* is a product question, and this service is where the
// other two catalog reads already have their product rules applied. Without
// this the picker showed scenario base images beside Debian and Ubuntu.
//
// Only presentation should call this. Anything resolving an image by name —
// the scenario launcher above all — must use GetDistributions, or a withheld
// image stops resolving and the scenario that declares it becomes unlaunchable.
// Hiding a thing from a menu must not uninstall it.
func (c *terminalCatalogService) GetOfferedDistributions(backend string) ([]dto.TTDistribution, error) {
	distributions, err := c.proxy.GetDistributions(backend)
	if err != nil {
		return nil, err
	}
	return FilterListedDistributions(distributions, c.unlistedDistributions()), nil
}

// FilterListedDistributions drops the unlisted names. Exported for testing.
func FilterListedDistributions(distributions []dto.TTDistribution, unlisted map[string]bool) []dto.TTDistribution {
	listed := make([]dto.TTDistribution, 0, len(distributions))
	for _, d := range distributions {
		if unlisted[strings.ToLower(d.Name)] {
			continue
		}
		listed = append(listed, d)
	}
	return listed
}

// GetCatalogSizes fetches sizes from tt-backend with a 60s TTL cache.
//
// Each entry is enriched with CPUMcpu from ocf-core's payment catalog so
// the wire stops conflating tt-backend's cpuset integer (raw CPU) with the
// effective budget cost. Custom sizes unknown to ocf-core's catalog land
// with CPUMcpu=0 — the frontend treats that as "unknown, fall back to raw".
func (c *terminalCatalogService) GetCatalogSizes() ([]dto.TTSize, error) {
	c.catalogSizesMu.RLock()
	if c.catalogSizesCache != nil && time.Since(c.catalogSizesCacheTime) < catalogCacheTTL {
		cached := c.catalogSizesCache
		c.catalogSizesMu.RUnlock()
		return cached, nil
	}
	c.catalogSizesMu.RUnlock()

	url := fmt.Sprintf("%s/%s/sizes", c.baseURL, c.apiVersion)
	var sizes []dto.TTSize
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(c.adminKey))

	err := utils.MakeExternalAPIJSONRequest("Terminal Trainer", "GET", url, nil, &sizes, opts)
	if err != nil {
		return nil, err
	}

	// Stamp the effective mCPU budget cost from the OCF catalog. Sizes the
	// catalog doesn't know about keep CPUMcpu=0 (sentinel for "unknown").
	for i := range sizes {
		sizes[i].CPUMcpu = catalog.MCPUFor(sizes[i].Key)
	}

	c.catalogSizesMu.Lock()
	c.catalogSizesCache = sizes
	c.catalogSizesCacheTime = time.Now()
	c.catalogSizesMu.Unlock()

	return sizes, nil
}

// GetCatalogFeatures fetches features from tt-backend with a 60s TTL cache
func (c *terminalCatalogService) GetCatalogFeatures() ([]dto.TTFeature, error) {
	c.catalogFeaturesMu.RLock()
	if c.catalogFeaturesCache != nil && time.Since(c.catalogFeaturesCacheTime) < catalogCacheTTL {
		cached := c.catalogFeaturesCache
		c.catalogFeaturesMu.RUnlock()
		return cached, nil
	}
	c.catalogFeaturesMu.RUnlock()

	url := fmt.Sprintf("%s/%s/features", c.baseURL, c.apiVersion)
	var features []dto.TTFeature
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(c.adminKey))

	err := utils.MakeExternalAPIJSONRequest("Terminal Trainer", "GET", url, nil, &features, opts)
	if err != nil {
		return nil, err
	}

	c.catalogFeaturesMu.Lock()
	c.catalogFeaturesCache = features
	c.catalogFeaturesCacheTime = time.Now()
	c.catalogFeaturesMu.Unlock()

	return features, nil
}

// NeedingPaidPlan is options with every size and feature refused,
// needs_paid_plan: what the machines menu previews of a machine on the servers
// the learner's plan does not include (SubscriptionPlan.GivesServerMachineFor),
// as paymentMiddleware.RefuseNeedsPaidPlan refuses its start. options is left
// as it is: a list judging several machines shares it. A lab run's options
// keep the plan's own verdicts, so the showcase lab still runs.
func NeedingPaidPlan(options *dto.SessionOptionsResponse) *dto.SessionOptionsResponse {
	refused := *options
	refused.AllowedSizes = slices.Clone(options.AllowedSizes)
	for i := range refused.AllowedSizes {
		refused.AllowedSizes[i].Allowed, refused.AllowedSizes[i].Reason = false, paymentModels.ReasonNeedsPaidPlan
	}
	refused.AllowedFeatures = slices.Clone(options.AllowedFeatures)
	for i := range refused.AllowedFeatures {
		refused.AllowedFeatures[i].Allowed, refused.AllowedFeatures[i].Reason = false, paymentModels.ReasonNeedsPaidPlan
	}
	return &refused
}

// ComputeSessionOptions computes allowed sizes and features given catalogs, a distribution, and a plan.
// Exported for testing.
func ComputeSessionOptions(
	distro dto.TTDistribution,
	allSizes []dto.TTSize,
	allFeatures []dto.TTFeature,
	plan *paymentModels.SubscriptionPlan,
) *dto.SessionOptionsResponse {
	// Build a lookup of size sort orders by normalized key
	sizeSortOrder := make(map[string]int, len(allSizes))
	for _, s := range allSizes {
		sizeSortOrder[catalog.NormalizeSizeKey(s.Key)] = s.SortOrder
	}

	// Determine the minimum size sort order for this distribution
	minSortOrder := 0
	if distro.MinSizeKey != "" {
		if so, ok := sizeSortOrder[catalog.NormalizeSizeKey(distro.MinSizeKey)]; ok {
			minSortOrder = so
		}
	}

	// Evaluate each size. All catalog sizes are admitted; the budget
	// engine sets RemainingCount per size downstream.
	//
	// We re-stamp CPUMcpu from the OCF catalog here so the field is
	// authoritative regardless of whether the caller passed in sizes that
	// already had it populated (GetCatalogSizes path) or bare TTSize
	// literals (tests / future callers). Sizes the catalog doesn't know
	// about keep CPUMcpu=0.
	allowedSizes := make([]dto.SessionOptionSize, 0, len(allSizes))
	for _, s := range allSizes {
		if s.SortOrder < minSortOrder {
			continue
		}
		s.CPUMcpu = catalog.MCPUFor(s.Key)
		allowedSizes = append(allowedSizes, dto.SessionOptionSize{TTSize: s, Allowed: true})
	}

	// Build a set of the distribution's supported features
	supportedFeatures := make(map[string]bool, len(distro.SupportedFeatures))
	for _, f := range distro.SupportedFeatures {
		supportedFeatures[f] = true
	}

	// Find the minimum sort order among allowed sizes (for min_size_key feature check)
	maxAllowedSortOrder := 0
	for _, s := range allowedSizes {
		if s.Allowed && s.SortOrder > maxAllowedSortOrder {
			maxAllowedSortOrder = s.SortOrder
		}
	}

	// Evaluate each feature
	allowedFeatures := make([]dto.SessionOptionFeature, 0, len(allFeatures))
	for _, f := range allFeatures {
		opt := dto.SessionOptionFeature{
			Key:         f.Key,
			Name:        f.Name,
			Description: f.Description,
			Allowed:     true,
			MinSizeKey:  f.MinSizeKey,
		}

		if !f.AlwaysAvailable && !supportedFeatures[f.Key] {
			opt.Allowed = false
			opt.Reason = "not_supported"
		} else if checker, ok := featurePlanMapping[f.Key]; ok && (plan == nil || !checker(plan)) {
			opt.Allowed = false
			opt.Reason = "plan_disabled"
		} else if f.MinSizeKey != "" {
			// Check if at least one allowed size meets the feature's minimum
			featureMinSortOrder := 0
			if so, ok := sizeSortOrder[catalog.NormalizeSizeKey(f.MinSizeKey)]; ok {
				featureMinSortOrder = so
			}
			if maxAllowedSortOrder < featureMinSortOrder {
				opt.Allowed = false
				opt.Reason = "size_too_small"
			}
		}

		allowedFeatures = append(allowedFeatures, opt)
	}

	return &dto.SessionOptionsResponse{
		Distribution:    distro,
		AllowedSizes:    allowedSizes,
		AllowedFeatures: allowedFeatures,
	}
}

// findDistribution returns the distribution a launch names, by name or by
// prefix, or nil when the catalog has none.
func findDistribution(distributions []dto.TTDistribution, distribution string) *dto.TTDistribution {
	for i := range distributions {
		if distributions[i].Name == distribution || distributions[i].Prefix == distribution {
			return &distributions[i]
		}
	}
	return nil
}

// GetSessionOptions validates a distribution and computes plan-intersected options
func (c *terminalCatalogService) GetSessionOptions(plan *paymentModels.SubscriptionPlan, distribution string, backend string) (*dto.SessionOptionsResponse, error) {
	distributions, err := c.proxy.GetDistributions(backend)
	if err != nil {
		return nil, fmt.Errorf("failed to get distributions: %w", err)
	}

	distro := findDistribution(distributions, distribution)
	if distro == nil {
		return nil, fmt.Errorf("distribution '%s' not found", distribution)
	}

	sizes, err := c.GetCatalogSizes()
	if err != nil {
		return nil, fmt.Errorf("failed to get catalog sizes: %w", err)
	}

	features, err := c.GetCatalogFeatures()
	if err != nil {
		return nil, fmt.Errorf("failed to get catalog features: %w", err)
	}

	return ComputeSessionOptions(*distro, sizes, features, plan), nil
}
