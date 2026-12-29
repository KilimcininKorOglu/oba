package rest

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/logging"
)

// ServerConfig holds REST server configuration.
type ServerConfig struct {
	Address      string
	TLSAddress   string
	TLSConfig    *tls.Config // Without it there is no TLS listener
	TokenKey     TokenKey    // Signs the tokens. Without one there are no tokens.
	TokenTTL     time.Duration
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	RateLimit    int
	CORSOrigins  []string
	AdminDNs     []string
}

// DefaultServerConfig returns default configuration.
func DefaultServerConfig() *ServerConfig {
	return &ServerConfig{
		Address:      ":8080",
		TokenTTL:     24 * time.Hour,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  120 * time.Second,
		RateLimit:    100,
		CORSOrigins:  []string{"*"},
	}
}

// Server is the REST API server.
type Server struct {
	config    *ServerConfig
	backend   *backend.ObaBackend
	logger    logging.Logger
	auth      *Authenticator
	handlers  *Handlers
	router    *Router
	server    *http.Server
	tlsServer *http.Server

	// Hot-reloadable settings
	rateLimit   atomic.Int64
	tokenTTL    int64 // atomic (nanoseconds)
	corsOrigins []string
	corsMu      sync.RWMutex
}

// NewServer creates a new REST server.
func NewServer(cfg *ServerConfig, be *backend.ObaBackend, logger logging.Logger) *Server {
	tokenKey := cfg.TokenKey
	if tokenKey == nil {
		tokenKey = FixedTokenKey("")
	}
	auth := NewAuthenticator(be, tokenKey, cfg.TokenTTL)
	handlers := NewHandlers(be, auth)

	router := NewRouter()

	s := &Server{
		config:      cfg,
		backend:     be,
		logger:      logger,
		auth:        auth,
		handlers:    handlers,
		router:      router,
		tokenTTL:    int64(cfg.TokenTTL),
		corsOrigins: cfg.CORSOrigins,
	}
	s.SetRateLimit(cfg.RateLimit)

	s.setupRoutes()
	s.setupMiddleware()

	return s
}

func (s *Server) setupRoutes() {
	s.router.GET("/api/v1/health", s.handlers.HandleHealth)
	s.router.GET("/api/v1/stats", s.handlers.HandleStats)
	s.router.GET("/api/v1/activities", s.handlers.HandleActivities)
	s.router.GET("/api/v1/config/public", s.handlers.HandleGetPublicConfig)

	s.router.POST("/api/v1/auth/bind", s.handlers.HandleBind)
	s.router.POST("/api/v1/auth/logout", s.handlers.HandleLogout)
	s.router.GET("/api/v1/auth/whoami", s.handlers.HandleWhoAmI)

	s.router.GET("/api/v1/entries/{dn}", s.handlers.HandleGetEntry)
	s.router.POST("/api/v1/entries", s.handlers.HandleAddEntry)
	s.router.PATCH("/api/v1/entries/{dn}", s.handlers.HandleModifyEntry)
	s.router.DELETE("/api/v1/entries/{dn}", s.handlers.HandleDeleteEntry)
	s.router.POST("/api/v1/entries/{dn}/move", s.handlers.HandleModifyDN)
	s.router.POST("/api/v1/entries/{dn}/disable", s.handlers.HandleDisableEntry)
	s.router.POST("/api/v1/entries/{dn}/enable", s.handlers.HandleEnableEntry)
	s.router.POST("/api/v1/entries/{dn}/unlock", s.handlers.HandleUnlockEntry)
	s.router.GET("/api/v1/entries/{dn}/lock-status", s.handlers.HandleGetLockStatus)

	s.router.POST("/api/v1/lock-status", s.handlers.HandleGetLockStatuses)

	s.router.GET("/api/v1/search", s.handlers.HandleSearch)
	s.router.GET("/api/v1/search/stream", s.handlers.HandleStreamSearch)

	s.router.POST("/api/v1/bulk", s.handlers.HandleBulk)

	s.router.POST("/api/v1/compare", s.handlers.HandleCompare)

	// ACL management endpoints
	s.router.GET("/api/v1/acl", s.handlers.HandleGetACL)
	s.router.GET("/api/v1/acl/rules", s.handlers.HandleGetACLRules)
	s.router.GET("/api/v1/acl/rules/{index}", s.handlers.HandleGetACLRule)
	s.router.POST("/api/v1/acl/rules", s.handlers.HandleAddACLRule)
	s.router.PUT("/api/v1/acl/rules/{index}", s.handlers.HandleUpdateACLRule)
	s.router.DELETE("/api/v1/acl/rules/{index}", s.handlers.HandleDeleteACLRule)
	s.router.PUT("/api/v1/acl/default", s.handlers.HandleSetDefaultPolicy)
	s.router.POST("/api/v1/acl/reload", s.handlers.HandleReloadACL)
	s.router.POST("/api/v1/acl/save", s.handlers.HandleSaveACL)
	s.router.POST("/api/v1/acl/validate", s.handlers.HandleValidateACL)

	// Own definitions of the schema
	s.router.GET(schemaPath, s.handlers.HandleGetSchema)
	s.router.POST(schemaPath+"/attributes", s.handlers.HandleAddField)
	s.router.DELETE(schemaPath+"/{oid}", s.handlers.HandleRemoveDefinition)

	// Config management endpoints
	s.router.GET("/api/v1/config", s.handlers.HandleGetConfig)
	s.router.GET("/api/v1/config/{section}", s.handlers.HandleGetConfigSection)
	s.router.PATCH("/api/v1/config/{section}", s.handlers.HandleUpdateConfigSection)
	s.router.POST("/api/v1/config/reload", s.handlers.HandleReloadConfig)
	s.router.POST("/api/v1/config/save", s.handlers.HandleSaveConfig)
	s.router.POST("/api/v1/config/validate", s.handlers.HandleValidateConfig)

	// Log management endpoints
	s.router.GET("/api/v1/logs", s.handlers.HandleGetLogs)
	s.router.GET("/api/v1/logs/stats", s.handlers.HandleGetLogStats)
	s.router.DELETE("/api/v1/logs", s.handlers.HandleClearLogs)
	s.router.GET("/api/v1/logs/export", s.handlers.HandleExportLogs)
	s.router.GET("/api/v1/logs/archives", s.handlers.HandleGetLogArchives)
	s.router.GET("/api/v1/logs/archives/stats", s.handlers.HandleGetLogArchiveStats)
	s.router.POST("/api/v1/logs/archive", s.handlers.HandleArchiveLogsNow)
	s.router.POST("/api/v1/logs/archives/cleanup", s.handlers.HandleCleanupArchives)

	// Cluster management endpoints
	s.router.GET("/api/v1/cluster/status", s.handlers.HandleClusterStatus)
	s.router.GET("/api/v1/cluster/health", s.handlers.HandleClusterHealth)
	s.router.GET("/api/v1/cluster/ready", s.handlers.HandleClusterReady)
	s.router.GET("/api/v1/cluster/leader", s.handlers.HandleClusterLeader)
	s.router.PUT(membersPath+"/{id}", s.handlers.HandlePutMember)
	s.router.DELETE(membersPath+"/{id}", s.handlers.HandleDeleteMember)
	s.router.POST("/api/v1/cluster/repair/uid", s.handlers.HandleRepairUIDUniqueness)
}

func (s *Server) setupMiddleware() {
	// Logging middleware first (outermost) to capture user info after auth
	s.router.Use(LoggingMiddleware(s.logger))

	s.router.Use(RecoveryMiddleware(s.logger))
	s.router.Use(ConnectionTrackingMiddleware(s.handlers))

	s.router.Use(CORSMiddleware(s.GetCORSOrigins))
	s.router.Use(RateLimitMiddleware(s.GetRateLimit))

	s.router.Protect(AuthMiddleware(s.auth, []string{
		"/api/v1/health",
		"/api/v1/auth/bind",
		"/api/v1/auth/logout",
		"/api/v1/config/public",
		"/api/v1/cluster/health",
		"/api/v1/cluster/ready"}))

	// Admin-only endpoints
	if len(s.config.AdminDNs) > 0 {
		s.router.Protect(AdminOnlyMiddleware(s.backend, s.config.AdminDNs, []string{
			"/api/v1/acl",
			"/api/v1/config",
			schemaPath,
			membersPath,
			"/api/v1/cluster/repair",
			"/api/v1/logs",
			"/api/v1/activities",
		}, []string{
			"/api/v1/config/public",
		}))
	}
}

// Start starts the REST server.
func (s *Server) Start() error {
	s.server = &http.Server{
		Addr:         s.config.Address,
		Handler:      s.router,
		ReadTimeout:  s.config.ReadTimeout,
		WriteTimeout: s.config.WriteTimeout,
		IdleTimeout:  s.config.IdleTimeout,
	}

	listener, err := net.Listen("tcp", s.config.Address)
	if err != nil {
		return err
	}

	s.logger.WithSource("system").Info("REST server started", "address", s.config.Address)

	go s.serve(s.server, listener)

	if s.config.TLSAddress != "" && s.config.TLSConfig != nil {
		s.tlsServer = &http.Server{
			Addr:         s.config.TLSAddress,
			Handler:      s.router,
			TLSConfig:    s.config.TLSConfig,
			ReadTimeout:  s.config.ReadTimeout,
			WriteTimeout: s.config.WriteTimeout,
			IdleTimeout:  s.config.IdleTimeout,
		}

		tlsListener, err := tls.Listen("tcp", s.config.TLSAddress, s.config.TLSConfig)
		if err != nil {
			return err
		}

		s.logger.WithSource("system").Info("REST TLS server started", "address", s.config.TLSAddress)

		go s.serve(s.tlsServer, tlsListener)
	}

	return nil
}

// serve accepts connections until the server stops. An earlier end is logged,
// because the API is then no longer reachable.
func (s *Server) serve(server *http.Server, listener net.Listener) {
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		s.logger.WithSource("system").Error("REST server failed", "address", server.Addr, "error", err)
	}
}

// Stop gracefully stops the REST server.
func (s *Server) Stop(ctx context.Context) error {
	if s.server != nil {
		if err := s.server.Shutdown(ctx); err != nil {
			return err
		}
	}

	if s.tlsServer != nil {
		if err := s.tlsServer.Shutdown(ctx); err != nil {
			return err
		}
	}

	s.handlers.StopAudit()
	s.logger.WithSource("system").Info("REST server stopped")
	return nil
}

// SetRateLimit updates the rate limit at runtime.
func (s *Server) SetRateLimit(requestsPerSecond int) {
	s.rateLimit.Store(int64(requestsPerSecond))
}

// GetRateLimit returns the current rate limit.
func (s *Server) GetRateLimit() int {
	return int(s.rateLimit.Load())
}

// SetTokenTTL updates the JWT token TTL at runtime.
func (s *Server) SetTokenTTL(ttl time.Duration) {
	atomic.StoreInt64(&s.tokenTTL, int64(ttl))
	if s.auth != nil {
		s.auth.SetTokenTTL(ttl)
	}
}

// GetTokenTTL returns the current token TTL.
func (s *Server) GetTokenTTL() time.Duration {
	return time.Duration(atomic.LoadInt64(&s.tokenTTL))
}

// SetCORSOrigins updates the allowed CORS origins at runtime.
func (s *Server) SetCORSOrigins(origins []string) {
	s.corsMu.Lock()
	defer s.corsMu.Unlock()
	s.corsOrigins = origins
}

// GetCORSOrigins returns the current CORS origins.
func (s *Server) GetCORSOrigins() []string {
	s.corsMu.RLock()
	defer s.corsMu.RUnlock()
	result := make([]string, len(s.corsOrigins))
	copy(result, s.corsOrigins)
	return result
}

// SetACLManager sets the ACL manager for ACL-related endpoints.
func (s *Server) SetACLManager(m *acl.Manager) {
	s.handlers.SetACLManager(m)
}

// SetConfigManager sets the config manager for config-related endpoints.
func (s *Server) SetConfigManager(m *config.ConfigManager) {
	s.handlers.SetConfigManager(m)
}

// SetCluster sets the source of the cluster endpoints.
func (s *Server) SetCluster(members Cluster) {
	s.handlers.SetCluster(members)
}

// SetLogCollector sets the source of the log endpoints. Call it after SetLogger.
func (s *Server) SetLogCollector(logs *logging.Collector) {
	s.handlers.SetLogCollector(logs)
}

// SetLogger sets the logger for log-related endpoints.
func (s *Server) SetLogger(logger logging.Logger) {
	s.handlers.SetLogger(logger)
}
