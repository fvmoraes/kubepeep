// Package application composes the complete Kube Peep core - logging, SQLite,
// Kubernetes runtime, services, selection, health and the HTTP application -
// independently of any transport. CLI (web), desktop (Wails) and tests consume
// the same composition, so business rules and security policies stay in one
// place.
package application

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	gingerhealth "github.com/fvmoraes/ginger/pkg/health"

	"github.com/fvmoraes/kubepeep/internal/adapters/kubernetes"
	"github.com/fvmoraes/kubepeep/internal/adapters/sqlite"
	"github.com/fvmoraes/kubepeep/internal/adapters/userdirs"
	"github.com/fvmoraes/kubepeep/internal/api"
	httpapp "github.com/fvmoraes/kubepeep/internal/app"
	"github.com/fvmoraes/kubepeep/internal/buildinfo"
	productconfig "github.com/fvmoraes/kubepeep/internal/config"
	"github.com/fvmoraes/kubepeep/internal/integration/aigateway"
	"github.com/fvmoraes/kubepeep/internal/integration/aiollama"
	"github.com/fvmoraes/kubepeep/internal/integration/kubeconfigimport"
	kuberuntime "github.com/fvmoraes/kubepeep/internal/integration/kubernetesruntime"
	"github.com/fvmoraes/kubepeep/internal/integration/secretservice"
	"github.com/fvmoraes/kubepeep/internal/logging"
	"github.com/fvmoraes/kubepeep/internal/observability"
	localruntime "github.com/fvmoraes/kubepeep/internal/runtime"
	actionservice "github.com/fvmoraes/kubepeep/internal/services/actions"
	"github.com/fvmoraes/kubepeep/internal/services/aisettings"
	"github.com/fvmoraes/kubepeep/internal/services/authorization"
	"github.com/fvmoraes/kubepeep/internal/services/clusterprofiles"
	contextservice "github.com/fvmoraes/kubepeep/internal/services/contexts"
	"github.com/fvmoraes/kubepeep/internal/services/dashboard"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	resourcecore "github.com/fvmoraes/kubepeep/internal/services/resources"
	"github.com/fvmoraes/kubepeep/internal/services/selection"
)

type Options struct {
	Layout        userdirs.Layout
	Config        productconfig.Config
	Kubeconfig    string
	KubeconfigSet bool
	Context       string
	ContextSet    bool
	Namespace     string
	NamespaceSet  bool
	LogOutput     io.Writer
	Port          int
	ExtraHosts    []string
	ExtraOrigins  []string
	// BootstrapAsync lets the desktop shell start before kubeconfig and client
	// activation. The headless server keeps synchronous startup semantics.
	BootstrapAsync bool
}

// Platform is the composed, transport-independent core returned by Compose.
type Platform struct {
	Handler    http.Handler
	Cleanups   []localruntime.NamedCleanup
	Port       int
	Origin     string
	Sessions   *api.SessionStore
	Generation api.GenerationSource
}

type namedChecker struct {
	name  string
	check func(context.Context) error
}

func (checker namedChecker) Name() string { return checker.name }

func (checker namedChecker) Check(ctx context.Context) error {
	return checker.check(ctx)
}

var _ gingerhealth.Checker = namedChecker{}

// Compose builds every backend component and the HTTP application. It is the
// single source of truth for wiring; both the web runtime and the desktop
// shell call it.
func Compose(ctx context.Context, options Options) (*Platform, error) {
	started := time.Now()
	if options.Layout.Root == "" {
		return nil, errors.New("startup: canonical layout is required")
	}
	if options.Port < 1 || options.Port > 65535 {
		return nil, errors.New("startup: port must be between 1 and 65535")
	}
	logOutput := options.LogOutput
	if logOutput == nil {
		logOutput = os.Stdout
	}
	logger, logSink, err := logging.New(options.Layout.Log, logOutput, logging.Options{})
	if err != nil {
		return nil, err
	}
	closeLogOnError := true
	defer func() {
		if closeLogOnError {
			_ = logSink.Close()
		}
	}()

	store, err := sqlite.Open(ctx, options.Layout.Database)
	if err != nil {
		return nil, err
	}
	closeStoreOnError := true
	defer func() {
		if closeStoreOnError {
			_ = store.Close()
		}
	}()
	profileRepository, err := clusterprofiles.NewRepository(store.SQLDB())
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	generation, err := api.NewGenerationStore()
	if err != nil {
		return nil, err
	}
	cursors, err := api.NewCursorCodec()
	if err != nil {
		return nil, err
	}
	var metricsRegistry *observability.Registry
	if options.Config.Observability.Metrics.Enabled {
		metricsRegistry = observability.NewRegistry()
	}
	cursorStore := api.NewCursorStoreWithMetrics(nil, metricsRegistry)
	tracing, err := observability.NewTracing(ctx, options.Config.Observability.OTel, metricsRegistry, func() {
		logger.Logger.LogAttrs(context.Background(), slog.LevelWarn, "trace export failed", slog.String("component", "observability"))
	})
	if err != nil {
		return nil, err
	}
	closeTracingOnError := true
	defer func() {
		if closeTracingOnError {
			shutdownContext, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := tracing.Shutdown(shutdownContext); err != nil {
				logger.Logger.LogAttrs(context.Background(), slog.LevelWarn, "trace shutdown failed", slog.String("component", "observability"))
			}
		}
	}()
	ctx = observability.WithTracing(ctx, tracing)
	sessions, err := api.NewSessionStore(0)
	if err != nil {
		return nil, err
	}
	protocol := options.Config.Resources.Protocol
	clientFactory, err := kubernetes.NewClientFactory(kubernetes.FactoryOptions{
		Metrics: metricsRegistry, QPS: float32(protocol.QPS), Burst: protocol.Burst,
		Protobuf: protocol.Protobuf, Compression: protocol.Compression,
	})
	if err != nil {
		return nil, err
	}
	kubernetesRuntime, err := kuberuntime.New(ctx, kubernetes.NewLoader(kubernetes.LoaderOptions{}), clientFactory)
	if err != nil {
		return nil, err
	}
	closeRuntimeOnError := true
	defer func() {
		if closeRuntimeOnError {
			_ = kubernetesRuntime.Close()
		}
	}()
	authorizationService, err := authorization.New(kubernetesRuntime, authorization.Options{})
	if err != nil {
		return nil, err
	}
	dashboardBackend, err := kuberuntime.NewDashboardBackend(kubernetesRuntime, authorizationService, dashboard.NewQueryBudget(options.Config.Dashboard.BlockTimeout.Duration))
	if err != nil {
		return nil, err
	}
	// The optional local metrics registry is created before the resource
	// backend so the list path can be instrumented from startup.
	resourceBackend, err := kuberuntime.NewResourceBackendWithOptions(kubernetesRuntime, authorizationService, resourcecore.TextRedactorFunc(func(value string) string {
		redacted, _ := dashboard.Redact(value)
		return redacted
	}), kuberuntime.ResourceBackendOptions{
		ListWindowTimeout:   options.Config.Resources.CollectionTimeout.Duration,
		Metrics:             metricsRegistry,
		StreamingLists:      os.Getenv("KUBEPEEP_STREAMING_LISTS") == "1",
		PartialMetadata:     &protocol.PartialMetadata,
		AdaptiveConcurrency: protocol.AdaptiveConcurrency,
		IntelligentPrefetch: protocol.IntelligentPrefetch,
		CursorMemory:        cursorStore,
		PodHistory:          sqlite.NewPodHistoryRepository(store),
		DiscoveryCacheDir:   filepath.Join(options.Layout.Cache, "discovery"),
	})
	if err != nil {
		return nil, err
	}
	dashboardBackend.ConfigureDiagnostics(metricsRegistry, resourceBackend)
	preferenceService := &resourcecore.PreferenceService{
		Repository: sqlite.NewPreferenceRepository(store),
		Detector:   resourcecore.DefaultSensitiveDetector{},
	}
	actionBackends, err := kuberuntime.NewActionBackends(kubernetesRuntime)
	if err != nil {
		return nil, err
	}
	actionAudit := kuberuntime.NewActionAuditSink(logger)
	actions, err := actionservice.NewActionService(ctx, authorizationService, kubernetesRuntime, actionBackends.Mutations, actionAudit)
	if err != nil {
		return nil, err
	}
	// Custom resources are resolved from the cached API catalog, so the bulk
	// delete never waits for discovery.
	actions.SetDeleteCatalog(resourceBackend)
	portForwards, err := actionservice.NewPortForwardService(ctx, authorizationService, kubernetesRuntime, actionBackends.PortForward, actionAudit)
	if err != nil {
		actions.Shutdown()
		return nil, err
	}
	execSessions, err := actionservice.NewExecService(ctx, authorizationService, kubernetesRuntime, actionBackends.Mutations, actionBackends.Exec, actionAudit)
	if err != nil {
		portForwards.Shutdown()
		actions.Shutdown()
		return nil, err
	}
	closeActionsOnError := true
	defer func() {
		if closeActionsOnError {
			resourceBackend.Close()
			execSessions.Shutdown()
			portForwards.Shutdown()
			actions.Shutdown()
		}
	}()
	coordinator, err := selection.NewCoordinator(generation, sessions, func(next string) {
		kubernetesRuntime.OnGeneration(next)
		authorizationService.InvalidateAll()
		dashboardBackend.OnGeneration(next)
		resourceBackend.OnGeneration(next)
		actions.OnGeneration(next)
		portForwards.OnGeneration(next)
		execSessions.OnGeneration(next)
	})
	if err != nil {
		return nil, err
	}
	closeCoordinatorOnError := true
	defer func() {
		if closeCoordinatorOnError {
			coordinator.Close()
		}
	}()
	selectionState, err := selection.NewState(coordinator, namespaces.SelectionBinding{Generation: generation.Current()}, namespaces.ScopeResolution{})
	if err != nil {
		return nil, err
	}
	resourceBackend.StartPodHistory(ctx, selectionState.Snapshot)
	profileService, err := clusterprofiles.NewService(profileRepository, home, selectionState)
	if err != nil {
		return nil, err
	}

	applicationChecker := namedChecker{name: "application", check: func(context.Context) error {
		if !logSink.Healthy() {
			return errors.New("local logging is unavailable")
		}
		return nil
	}}
	sqliteChecker := namedChecker{name: "sqlite", check: store.SQLDB().PingContext}
	snapshots, err := api.NewCheckerSnapshotProvider(
		api.InitialSnapshot(),
		0,
		api.HealthyCheck(api.ComponentApplication, applicationChecker, "Application is ready.", "APPLICATION_UNAVAILABLE", "The local application is unavailable."),
		api.HealthyCheck(api.ComponentSQLite, sqliteChecker, "SQLite is available.", "SQLITE_UNAVAILABLE", "SQLite is unavailable."),
	)
	if err != nil {
		return nil, fmt.Errorf("startup: create health provider: %w", err)
	}
	profileService.Importer = &kubeconfigimport.Importer{Home: home}
	contexts, err := contextservice.NewService(profileRepository, kubernetesRuntime, selectionState, snapshots)
	if err != nil {
		return nil, err
	}
	profileService.Remover = contexts
	var explicitPath, explicitContext *string
	if options.KubeconfigSet {
		explicitPath = &options.Kubeconfig
	}
	if options.ContextSet {
		explicitContext = &options.Context
	}
	ephemeralNamespace := ""
	if options.NamespaceSet {
		ephemeralNamespace = options.Namespace
	}
	bootstrapRequest := contextservice.BootstrapRequest{
		ExplicitPath: explicitPath, ExplicitContext: explicitContext, EphemeralNS: ephemeralNamespace,
	}
	if !options.BootstrapAsync {
		if err := contexts.Bootstrap(ctx, bootstrapRequest); err != nil {
			return nil, fmt.Errorf("startup: bootstrap Kubernetes selection: %w", err)
		}
	}
	namespaceRepository := sqlite.NewNamespaceScopeRepository(store)
	namespaceService := namespaces.NewService(namespaceRepository, selectionState, kubernetesRuntime)

	// AI settings core (5E). The vault is resolved lazily on the first
	// credential operation, so a disabled AI performs no vault reads at startup.
	// Linux uses the Secret Service; other platforms await their native adapters
	// (Keychain/Credential Manager) and fall back to consented memory meanwhile.
	aiSettings := aisettings.NewService(aisettings.NewLazyVault(func(ctx context.Context) aisettings.Vault {
		if runtime.GOOS != "linux" {
			return nil
		}
		vault, err := secretservice.New()
		if err != nil {
			return nil
		}
		return vault
	}), time.Now)

	// AI egress gateway (5D/5F): the single network boundary. Ollama is local
	// loopback-only; the transport refuses any non-loopback destination. The
	// adapter exposes the handler-facing preview/analyze contract.
	aiEndpoint, _ := aiollama.ParseEndpoint("http://127.0.0.1:11434")
	aiGateway := aigateway.NewGateway(aigateway.NewHTTPTransport(30*time.Second), aiollama.DefaultDescriptor, aiEndpoint, aigateway.CostBudget{MaxTokens: 16384})
	aiAnalysis := newAIAnalysisAdapter(aiGateway)

	gingerConfig := options.Config.ToGinger(options.Layout.Database)
	application, err := httpapp.New(httpapp.Options{
		Config: &gingerConfig,
		Port:   options.Port,
		Build: api.BuildInfo{
			Version:   buildinfo.Version,
			Commit:    buildinfo.Commit,
			BuildDate: buildinfo.BuildDate,
		},
		Snapshots:     snapshots,
		Profiles:      profileService,
		Contexts:      contexts,
		Scopes:        namespaceService,
		Namespaces:    kubernetesRuntime,
		Permissions:   authorizationService,
		Selection:     selectionState,
		Dashboard:     dashboardBackend,
		Resources:     resourceBackend,
		Investigation: resourceBackend,
		AISettings:    aiSettings,
		AIAnalysis:    aiAnalysis,
		Diagnostics:   dashboardBackend,
		Streams:       resourceBackend,
		Preferences:   preferenceService,
		Actions:       actions,
		PortForwards:  portForwards,
		Exec:          execSessions,
		Cursors:       cursors,
		CursorStore:   cursorStore,
		Generation:    generation,
		Sessions:      sessions,
		Logger:        logger,
		ExtraHosts:    options.ExtraHosts,
		ExtraOrigins:  options.ExtraOrigins,
		Metrics:       metricsRegistry,
		Tracing:       tracing,
	})
	if err != nil {
		return nil, fmt.Errorf("startup: compose HTTP application: %w", err)
	}
	var bootstrapCancel context.CancelFunc
	var bootstrapDone chan struct{}
	if options.BootstrapAsync {
		bootstrapCtx, cancel := context.WithCancel(ctx)
		bootstrapCancel = cancel
		bootstrapDone = make(chan struct{})
		go func() {
			defer close(bootstrapDone)
			if err := contexts.Bootstrap(bootstrapCtx, bootstrapRequest); err != nil && !errors.Is(err, context.Canceled) {
				logger.Logger.LogAttrs(bootstrapCtx, slog.LevelError, "selection bootstrap failed", slog.String("component", "lifecycle"), slog.Any("error", err))
			}
		}()
	}

	closeStoreOnError = false
	closeLogOnError = false
	closeRuntimeOnError = false
	closeCoordinatorOnError = false
	closeActionsOnError = false
	closeTracingOnError = false
	// Structured lifecycle events (O-05/O-02): the log handler emits both the
	// human "duration" string and the numeric duration_ms for aggregation.
	logger.Logger.LogAttrs(context.Background(), slog.LevelInfo, "startup",
		slog.String("component", "lifecycle"),
		slog.Duration("duration", time.Since(started)))
	return &Platform{
		Handler:    application.Handler,
		Port:       options.Port,
		Origin:     application.Origin,
		Sessions:   sessions,
		Generation: generation,
		Cleanups: []localruntime.NamedCleanup{
			{Name: "Kubernetes actions", Func: func(context.Context) error {
				execSessions.Shutdown()
				portForwards.Shutdown()
				actions.Shutdown()
				return nil
			}},
			{Name: "selection coordinator", Func: func(context.Context) error { coordinator.Close(); return nil }},
			{Name: "Kubernetes clients", Func: func(context.Context) error { return kubernetesRuntime.Close() }},
			{Name: "trace exporter", Func: tracing.Shutdown},
			{Name: "local log", Func: func(context.Context) error { return logSink.Close() }},
			{Name: "SQLite", Func: func(context.Context) error { return store.Close() }},
			// Resource watches drain queued history before LIFO cleanup closes SQLite.
			{Name: "Kubernetes resource watches", Func: func(context.Context) error { resourceBackend.Close(); return nil }},
			{Name: "background selection bootstrap", Func: func(shutdown context.Context) error {
				if bootstrapCancel == nil {
					return nil
				}
				bootstrapCancel()
				select {
				case <-bootstrapDone:
					return nil
				case <-shutdown.Done():
					return fmt.Errorf("startup: stop background selection bootstrap: %w", shutdown.Err())
				}
			}},
			// Cleanup registries run LIFO: being last makes this lifecycle
			// event the first shutdown write, while the log sink is still open.
			{Name: "lifecycle log", Func: func(context.Context) error {
				logger.Logger.LogAttrs(context.Background(), slog.LevelInfo, "shutdown",
					slog.String("component", "lifecycle"),
					slog.Duration("duration", time.Since(started)))
				return nil
			}},
		},
	}, nil
}
