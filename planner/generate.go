package planner

import (
	"slices"
	"strings"

	"github.com/railwayapp/railpack/core"
	"github.com/railwayapp/railpack/core/app"
	c "github.com/railwayapp/railpack/core/config"
	"github.com/railwayapp/railpack/core/generate"
	"github.com/railwayapp/railpack/core/logger"
	"github.com/railwayapp/railpack/core/mise"
	"github.com/railwayapp/railpack/core/plan"
	"github.com/railwayapp/railpack/core/providers"
	"github.com/railwayapp/railpack/core/providers/cpp"
	"github.com/railwayapp/railpack/core/providers/deno"
	"github.com/railwayapp/railpack/core/providers/dotnet"
	"github.com/railwayapp/railpack/core/providers/elixir"
	"github.com/railwayapp/railpack/core/providers/gleam"
	"github.com/railwayapp/railpack/core/providers/golang"
	"github.com/railwayapp/railpack/core/providers/java"
	"github.com/railwayapp/railpack/core/providers/php"
	"github.com/railwayapp/railpack/core/providers/procfile"
	"github.com/railwayapp/railpack/core/providers/python"
	"github.com/railwayapp/railpack/core/providers/ruby"
	"github.com/railwayapp/railpack/core/providers/rust"
	"github.com/railwayapp/railpack/core/providers/shell"
	"github.com/railwayapp/railpack/core/providers/staticfile"
	"github.com/railwayapp/railpack/core/providers/zig"
)

// GenerateBuildPlan mirrors railpack's core.GenerateBuildPlan but accepts an
// explicit provider list, letting callers inject or extend providers without
// patching railpack itself. Every railpack symbol it touches is exported, so
// this compiles against an unmodified railpack dependency.
//
// It is exported for the same reason it had to be written: railpack keeps the
// equivalent hook unexported, which is why sugapack reimplements it here.
// Callers wanting their own providers pass DefaultProviders() with entries
// added or replaced.
//
// Adapted from github.com/railwayapp/railpack v0.46.2 core.GenerateBuildPlan.
// Keep in sync when bumping the railpack version.
func GenerateBuildPlan(a *app.App, env *app.Environment, options *core.GenerateBuildPlanOptions, allProviders []providers.Provider) (*core.BuildResult, error) {
	log := logger.NewLogger()

	config, err := core.GetConfig(a, env, options, log)
	if err != nil {
		return failedBuildResult(log, err)
	}

	ctx, err := generate.NewGenerateContext(a, env, config, log)
	if err != nil {
		return failedBuildResult(log, err)
	}

	if options.PreviousVersions != nil {
		for name, version := range options.PreviousVersions {
			ctx.Resolver.SetPreviousVersion(name, version)
		}
	}

	providerToUse, detectedProviderName := selectProvider(ctx, config, allProviders)
	ctx.Metadata.Set("providers", detectedProviderName)

	if providerToUse != nil {
		if err := providerToUse.Plan(ctx); err != nil {
			return failedBuildResult(log, err)
		}
	}

	// Support apps that declare a start command in a Procfile.
	procfileProvider := &procfile.ProcfileProvider{}
	if _, err := procfileProvider.Plan(ctx); err != nil {
		return failedBuildResult(log, err)
	}

	buildPlan, resolvedPackages, err := ctx.Generate()
	if err != nil {
		return failedBuildResult(log, err)
	}

	railpackVersion := options.RailpackVersion
	if railpackVersion == "" {
		railpackVersion = "dev"
	}
	// Bake the builder version into the runtime image for observability.
	buildPlan.Deploy.Variables["RAILPACK_VERSION"] = railpackVersion

	if providerToUse != nil {
		providerToUse.CleansePlan(buildPlan)
	}

	if env != nil {
		disabledCaches, _ := env.GetConfigVariableList("DISABLE_CACHES")
		if len(disabledCaches) > 1 && slices.Contains(disabledCaches, "*") {
			log.LogWarn("RAILPACK_DISABLE_CACHES contains `*`; all other cache keys will be ignored.")
		}
		disablePlanCaches(buildPlan, disabledCaches)
	}

	if !core.ValidatePlan(buildPlan, a, log, &core.ValidatePlanOptions{
		ErrorMissingStartCommand: options.ErrorMissingStartCommand,
		ProviderToUse:            providerToUse,
	}) {
		return &core.BuildResult{Success: false, Logs: log.Logs}, nil
	}

	return &core.BuildResult{
		RailpackVersion:   railpackVersion,
		Plan:              buildPlan,
		ResolvedPackages:  resolvedPackages,
		Metadata:          ctx.Metadata.Properties,
		DetectedProviders: []string{detectedProviderName},
		Logs:              log.Logs,
		Success:           true,
	}, nil
}

// failedBuildResult mirrors railpack's unexported core.failedBuildResult: only
// transient failures are returned as an error.
func failedBuildResult(log *logger.Logger, err error) (*core.BuildResult, error) {
	log.LogError("%s", err.Error())

	result := &core.BuildResult{Success: false, Logs: log.Logs}
	if mise.IsTemporary(err) {
		return result, err
	}
	return result, nil
}

// disablePlanCaches mirrors railpack's unexported core.disablePlanCaches.
func disablePlanCaches(buildPlan *plan.BuildPlan, disabledCaches []string) {
	if slices.Contains(disabledCaches, "*") {
		clear(buildPlan.Caches)
		for i := range buildPlan.Steps {
			buildPlan.Steps[i].Caches = nil
		}
		return
	}

	isDisabled := func(cache string) bool { return slices.Contains(disabledCaches, cache) }
	for _, cache := range disabledCaches {
		delete(buildPlan.Caches, cache)
	}
	for i := range buildPlan.Steps {
		buildPlan.Steps[i].Caches = slices.DeleteFunc(buildPlan.Steps[i].Caches, isDisabled)
	}
}

// selectProvider mirrors railpack's unexported core.getProviders, but takes the
// provider list as a parameter instead of hardcoding GetLanguageProviders().
// This is the single hook the PR was trying to add upstream.
//
// Adapted from github.com/railwayapp/railpack v0.46.2 core.getProviders.
func selectProvider(ctx *generate.GenerateContext, config *c.Config, allProviders []providers.Provider) (providers.Provider, string) {
	var providerToUse providers.Provider
	var detectedProvider string

	// Detect regardless of an explicit config.Provider so we can still report
	// what kind of app this is.
	for _, provider := range allProviders {
		matched, err := provider.Detect(ctx)
		if err != nil {
			ctx.Logger.LogWarn("Failed to detect provider `%s`: %s", provider.Name(), err.Error())
			continue
		}

		if matched {
			detectedProvider = provider.Name()

			if config.Provider == nil {
				if err := provider.Initialize(ctx); err != nil {
					ctx.Logger.LogWarn("Failed to initialize provider `%s`: %s", provider.Name(), err.Error())
					continue
				}
				ctx.Logger.LogInfo("Detected %s", capitalizeFirst(provider.Name()))
				providerToUse = provider
			}
			break
		}
	}

	if config.Provider != nil {
		provider := providerByName(*config.Provider, allProviders)
		if provider == nil {
			ctx.Logger.LogWarn("Provider `%s` not found", *config.Provider)
			return providerToUse, detectedProvider
		}
		if err := provider.Initialize(ctx); err != nil {
			ctx.Logger.LogWarn("Failed to initialize provider `%s`: %s", *config.Provider, err.Error())
			return providerToUse, detectedProvider
		}
		ctx.Logger.LogInfo("Using provider %s from config", capitalizeFirst(*config.Provider))
		providerToUse = provider
	}

	return providerToUse, detectedProvider
}

// providerByName looks up a provider by name (case-insensitive). Replaces
// providers.GetProvider, which only searches railpack's built-in list.
func providerByName(name string, list []providers.Provider) providers.Provider {
	for _, p := range list {
		if strings.EqualFold(p.Name(), name) {
			return p
		}
	}
	return nil
}

// capitalizeFirst reimplements railpack's internal/utils.CapitalizeFirst, which
// lives under an internal/ path and cannot be imported from here.
func capitalizeFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// DefaultProviders returns the provider list used for plan generation. It
// mirrors railpack's providers.GetLanguageProviders() with the Node provider
// swapped for sugapack's wrapper. The list is reproduced explicitly (rather
// than mutating the built-in slice) so the ordering — which determines
// detection priority — is visible. TestDefaultProvidersMatchRailpack fails when
// it drifts from GetLanguageProviders.
//
// The returned slice is freshly built, so callers may reorder or replace
// entries before handing it to GenerateBuildPlan.
func DefaultProviders() []providers.Provider {
	return []providers.Provider{
		&php.PhpProvider{},
		&golang.GoProvider{},
		&java.JavaProvider{},
		&rust.RustProvider{},
		&ruby.RubyProvider{},
		&elixir.ElixirProvider{},
		&python.PythonProvider{},
		&deno.DenoProvider{},
		&dotnet.DotnetProvider{},
		&sugapackNodeProvider{}, // wraps node.NodeProvider
		&gleam.GleamProvider{},
		&cpp.CppProvider{},
		&zig.ZigProvider{},
		&staticfile.StaticfileProvider{},
		&shell.ShellProvider{},
	}
}
