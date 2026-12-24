package routes

import (
	"time"

	"github.com/gin-gonic/gin"

	"event_hub/src/config"
	"event_hub/src/db"
	"event_hub/src/handlers"
	"event_hub/src/metrics"
	"event_hub/src/middleware"
	"event_hub/src/repositories"
	"event_hub/src/services"
	"event_hub/src/utils"
)

// Version is the reported service version. It is a development marker until a
// build supplies one through linker flags.
var Version = "dev"

// Dependencies holds everything the router needs to serve requests.
type Dependencies struct {
	Config     *config.Config
	DB         *db.DB
	Health     *handlers.HealthHandler
	Events     *handlers.EventHandler
	Signals    *handlers.SignalHandler
	Labels     *handlers.LabelHandler
	Actions    *handlers.ActionHandler
	Deliveries *handlers.DeliveryHandler
	Metrics    *handlers.MetricsHandler

	// Registry is exposed so the intake and delivery services can count what they
	// store and send. It is the same instance the metrics endpoint renders.
	Registry *metrics.Registry

	// DeliveryService is exposed so the process entry point can start the worker
	// over the same instance the handlers read from.
	DeliveryService *services.DeliveryService

	// RetentionService is exposed so the process entry point can start the
	// retention worker over the same instance the repository is wired into.
	RetentionService *services.RetentionService
}

// BuildDependencies wires the service dependencies from configuration and the
// live database connection. The health handler receives the real connection so a
// broken database is reported instead of hidden behind a nil checker.
func BuildDependencies(cfg *config.Config, conn *db.DB) (*Dependencies, error) {
	// The label service is built first because both intake paths depend on it.
	// One instance is shared so a direct submission and a signal-derived event
	// are classified by the same rules.
	labelRepo := repositories.NewLabelRuleRepository(conn.Conn())
	labelService := services.NewLabelService(labelRepo)

	// Action rules and channels are managed through their own service. It does
	// not deliver anything, so rule management keeps working even when a
	// destination is unreachable.
	channelRepo := repositories.NewChannelRepository(conn.Conn())
	actionRuleRepo := repositories.NewActionRuleRepository(conn.Conn())
	actionService := services.NewActionService(channelRepo, actionRuleRepo)

	// The adaptor router is built once and shared by both consumers. It is the
	// only place a channel kind becomes a process, so the action service and the
	// delivery service agree on which kinds exist without either of them
	// knowing how an action is performed.
	adaptorRouter, err := BuildAdaptorRouter(cfg)
	if err != nil {
		return nil, err
	}
	actionService.WithChannelValidator(adaptorRouter)

	// The planner is built before the intake services because both of them
	// depend on it. One instance is shared so a direct submission and a
	// signal-derived event are routed by the same rules.
	planner := services.NewDeliveryPlannerService(actionRuleRepo, channelRepo)

	// The registry is created before the services because each of them counts
	// into it. One instance is shared so the metrics endpoint renders exactly
	// what the intake and delivery paths recorded.
	registry := metrics.NewRegistry()

	eventRepo := repositories.NewEventRepository(conn.Conn())
	eventService := services.NewEventService(eventRepo, labelService, planner, cfg.AuditWriteFailClosed).
		WithMetrics(registry)

	// The signal path reuses the event repository so a promoted signal and a
	// direct submission land in the same table through the same insert.
	signalRepo := repositories.NewSignalRuleRepository(conn.Conn())
	signalService := services.NewSignalService(signalRepo, eventRepo, labelService, planner, cfg.AuditWriteFailClosed).
		WithMetrics(registry)

	// The delivery service executes the rows the intake paths wrote. It is
	// separate from the planner because planning must stay fast while sending
	// may be slow or fail.
	// The delivery repository is the only one that needs the dialect: its claim
	// query uses row locking on PostgreSQL and a single-writer transaction on
	// SQLite.
	deliveryRepo := repositories.NewDeliveryRepository(conn.Conn(), conn.Dialect())
	deliveryService := services.NewDeliveryService(
		deliveryRepo,
		channelRepo,
		eventRepo,
		adaptorRouter,
		cfg.DeliveryMaxAttempts,
		time.Duration(cfg.DeliveryBackoffBaseMs)*time.Millisecond,
	).WithMetrics(registry)
	// The retention service is built over the event repository so the sweep
	// removes rows through the same owner that writes them. It is separate from
	// the delivery service because retention is maintenance, not delivery.
	retentionService := services.NewRetentionService(
		eventRepo,
		time.Duration(cfg.RetentionDays)*24*time.Hour,
		cfg.RetentionBatchSize,
	).WithRecorder(registry)

	return &Dependencies{
		Config:           cfg,
		DB:               conn,
		Health:           handlers.NewHealthHandler(conn, Version),
		Events:           handlers.NewEventHandler(eventService, cfg.DefaultListLimit, cfg.MaxListLimit).WithRedaction(cfg.RedactFields),
		Signals:          handlers.NewSignalHandler(signalService),
		Labels:           handlers.NewLabelHandler(labelService),
		Actions:          handlers.NewActionHandler(actionService),
		Deliveries:       handlers.NewDeliveryHandler(deliveryService, cfg.DefaultListLimit, cfg.MaxListLimit),
		Metrics:          handlers.NewMetricsHandler(registry, deliveryRepo),
		Registry:         registry,
		DeliveryService:  deliveryService,
		RetentionService: retentionService,
	}, nil
}

// NewRouter assembles the HTTP routes.
func NewRouter(deps *Dependencies) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(utils.RequestIDMiddleware())

	// The dashboard document is public static content. Its data requests still
	// use the authenticated /v1 endpoints below. The configured caller
	// identities are handed to the page so its identity field can be a dropdown.
	var dashboardIdentities []string
	if deps.Config != nil {
		dashboardIdentities = deps.Config.DashboardIdentities
	}
	registerWebDashboard(router, dashboardIdentities)

	// Health is deliberately unauthenticated: an operator must be able to probe
	// the service without holding an identity.
	router.GET("/healthz", deps.Health.Health)

	// Metrics is unauthenticated for the same reason as health: a standard
	// Prometheus scrape configuration cannot supply a caller identity, and a
	// metrics endpoint nobody can scrape does not satisfy the observability
	// requirement. It exposes counts only, never event content.
	router.GET("/metrics", deps.Metrics.Metrics)

	// Every data endpoint requires a caller identity. The middleware validates it
	// and discards it; nothing downstream stores it.
	v1 := router.Group("/v1")
	v1.Use(middleware.RequireIdentity())
	{
		v1.POST("/events", deps.Events.Create)
		v1.POST("/events/batch", deps.Events.CreateBatch)
		v1.GET("/events", deps.Events.List)
		// Facets is registered before the identifier route so the static path is
		// matched first; it returns the distinct filter values the dashboard
		// offers as dropdowns.
		v1.GET("/events/facets", deps.Events.Facets)
		v1.GET("/events/:id", deps.Events.Get)

		// A signal is evaluated against the enabled rules; only a match produces
		// an event, so this endpoint is not an alias for POST /events.
		v1.POST("/signals", deps.Signals.Submit)

		v1.GET("/signal-rules", deps.Signals.ListRules)
		v1.POST("/signal-rules", deps.Signals.CreateRule)
		v1.GET("/signal-rules/:id", deps.Signals.GetRule)
		v1.PUT("/signal-rules/:id", deps.Signals.UpdateRule)
		v1.DELETE("/signal-rules/:id", deps.Signals.DeleteRule)

		// Label rules only describe an event that already exists. They never
		// decide whether an event is recorded, so these endpoints are separate
		// from the signal rule endpoints.
		v1.GET("/label-rules", deps.Labels.ListRules)
		v1.POST("/label-rules", deps.Labels.CreateRule)
		v1.GET("/label-rules/:id", deps.Labels.GetRule)
		v1.PUT("/label-rules/:id", deps.Labels.UpdateRule)
		v1.DELETE("/label-rules/:id", deps.Labels.DeleteRule)

		// A channel is a destination and an action rule selects one. They are
		// separate resources because several rules may notify the same
		// destination, so an address change stays a single-row edit.
		v1.GET("/channels", deps.Actions.ListChannels)
		v1.POST("/channels", deps.Actions.CreateChannel)
		v1.GET("/channels/:id", deps.Actions.GetChannel)
		v1.PUT("/channels/:id", deps.Actions.UpdateChannel)
		v1.DELETE("/channels/:id", deps.Actions.DeleteChannel)

		// Action rules are the only rule type that may route on a label, so a
		// high-risk event can reach a different destination by configuration.
		v1.GET("/action-rules", deps.Actions.ListRules)
		v1.POST("/action-rules", deps.Actions.CreateRule)
		v1.GET("/action-rules/:id", deps.Actions.GetRule)
		v1.PUT("/action-rules/:id", deps.Actions.UpdateRule)
		v1.DELETE("/action-rules/:id", deps.Actions.DeleteRule)

		// A delivery row is created only by the intake path, inside the
		// transaction that stores the event, so these endpoints are read-only.
		// Letting a caller create one directly would allow a delivery with no
		// event behind it.
		v1.GET("/deliveries", deps.Deliveries.List)
		v1.GET("/deliveries/:id", deps.Deliveries.Get)
	}

	return router
}
