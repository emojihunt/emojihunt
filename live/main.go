package main

import (
	"context"
	"crypto/hmac"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	_ "net/http/pprof"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"

	"github.com/emojihunt/emojihunt/drive"
	"github.com/emojihunt/emojihunt/live/client"
	"github.com/emojihunt/emojihunt/state"
	"github.com/emojihunt/emojihunt/util"
	"github.com/getsentry/sentry-go"
	"github.com/gorilla/websocket"
	"github.com/labstack/echo-contrib/echoprometheus"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var prod = flag.Bool("prod", false, "selects development or production")

func init() { flag.Parse() }

type Server struct {
	drive    *drive.Client
	echo     *echo.Echo
	cookie   *util.SessionCookie
	token    string
	upgrader *websocket.Upgrader

	mutex   sync.Mutex // hold while accessing everything below
	cctr    int64      // unique client ids, not reused
	clients map[int64]*Client
	server  bool // is the api server attached

	settings *client.SettingsMessage  // cache the last settings message
	rewind   []*state.LiveSyncMessage // cache recent sync messages
	sheets   map[string]time.Time
	users    map[string][2]string

	presenceChanged bool
}

type Client struct {
	ch       chan state.LiveMessage
	presence map[int64]bool // puzzle -> active/backgrounded
	user     string         // discord id
}

var (
	rxConnections = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "live_rx_clients",
		Help: "The total number of active Rx connections",
	})
	txConnections = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "live_tx_clients",
		Help: "The total number of active Tx connections",
	})
	activityPings = promauto.NewCounter(prometheus.CounterOpts{
		Name: "activity_pings",
		Help: "A running count of activity pings received from clients",
	})
	presencePuzzles = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "presence_puzzles",
		Help: "The total number of puzzles being worked on",
	})
	presenceUserPuzzles = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "presence_user_puzzles",
		Help: "The total number of users*puzzles being worked on",
	})
)

func main() {
	// Initialize Sentry
	util.SentryInit()
	defer sentry.Flush(time.Second * 5)
	defer func() {
		if err := recover(); err != nil {
			sentry.CurrentHub().Recover(err)
			panic(err)
		}
	}()

	// Debug Server
	// - http://localhost:7070/debug/pprof/goroutine?debug=2
	// - http://localhost:7070/metrics
	http.Handle("/metrics", promhttp.Handler())
	go http.ListenAndServe(":7070", nil)

	// Set up the main context, which is cancelled on Ctrl-C
	ctx, _ := signal.NotifyContext(context.Background(), os.Interrupt)

	// Start web server
	var appOrigins = util.AppOrigins(*prod)
	var s = &Server{
		drive:  drive.NewClient(ctx, *prod),
		echo:   echo.New(),
		cookie: util.NewSessionCookie(),
		token:  util.HuntbotToken(),
		upgrader: &websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool {
				if r.Header.Get("Origin") == "" {
					return true
				}
				for _, origin := range appOrigins {
					if strings.EqualFold(r.Header.Get("Origin"), origin) {
						return true
					}
				}
				return false
			},
		},
		clients: make(map[int64]*Client),
		users:   make(map[string][2]string),
	}
	go s.HandleMetrics()

	s.echo.HideBanner = true
	s.echo.Use(util.SentryMiddleware)
	s.echo.Use(echoprometheus.NewMiddlewareWithConfig(echoprometheus.MiddlewareConfig{
		Subsystem: "echo",
		AfterNext: func(c echo.Context, err error) {
			if c.IsWebSocket() {
				log.Printf("status=%d committed=%t err=%T: %v",
					c.Response().Status,
					c.Response().Committed,
					err, err)
			}
		},
	}))
	s.echo.Use(middleware.RecoverWithConfig(middleware.RecoverConfig{
		DisablePrintStack: true,
	}))
	s.echo.Use(middleware.CORSWithConfig(middleware.CORSConfig{
		AllowCredentials: true,
		AllowOrigins:     appOrigins,
	}))
	s.echo.HTTPErrorHandler = s.ErrorHandler

	s.echo.GET("/", func(c echo.Context) error {
		s.mutex.Lock()
		defer s.mutex.Unlock()
		return c.JSON(http.StatusOK, map[string]any{
			"instance": os.Getenv("FLY_MACHINE_VERSION"),
			"status":   "healthy",
			"websocket": map[string]any{
				"rx": len(s.clients),
				"tx": s.server,
			},
		})
	})
	s.echo.GET("/robots.txt", func(c echo.Context) error {
		return c.String(http.StatusOK, "User-agent: *\nDisallow: /\n")
	})
	s.echo.GET("/tx", s.Transmit, s.HuntbotMiddleware)
	s.echo.GET("/rx", s.Receive, s.cookie.AuthenticationMiddleware)

	go func() {
		err := s.echo.Start(":9090")
		if !errors.Is(err, http.ErrServerClosed) {
			log.Panicf("echo.Start: %s", err)
		}
	}()
	go func() {
		for {
			select {
			case <-time.After(5 * time.Second):
				s.MaybeSendPresenceUpdate()
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		hub := sentry.CurrentHub().Clone()
		hub.ConfigureScope(func(scope *sentry.Scope) {
			scope.SetTag("task", "sheets")
		})
		for {
			select {
			case <-time.After(20 * time.Second):
				err := s.MaybeSendSheetsUpdate()
				if err != nil {
					hub.CaptureException(err)
				}
			case <-ctx.Done():
				return
			}
		}
	}()

	log.Print("press ctrl+C to exit")
	<-ctx.Done()

	log.Print("shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.echo.Shutdown(ctx); err != nil {
		log.Panicf("echo.Shutdown: %s", err)
	}
}

func (s *Server) HuntbotMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if hmac.Equal(
			[]byte(c.Request().Header.Get(echo.HeaderAuthorization)),
			[]byte(s.token),
		) {
			return next(c)
		} else {
			return echo.NewHTTPError(http.StatusUnauthorized, "missing or invalid bearer token")
		}
	}
}

func (s *Server) ErrorHandler(err error, c echo.Context) {
	if _, ok := err.(*websocket.CloseError); ok {
		// Ignore ordinary websocket closure
	} else if v, ok := err.(net.Error); ok && v.Timeout() {
		// Ignore ping-timed-out error
	} else if _, ok := err.(*echo.HTTPError); ok {
		// Handle 404s and similar errors
		s.echo.DefaultHTTPErrorHandler(err, c)
	} else {
		// Report unexpected errors to Sentry
		hub, ok := c.Get(util.SentryContextKey).(*sentry.Hub)
		if !ok {
			hub = sentry.CurrentHub().Clone()
		}
		hub.CaptureException(err)

		// Don't invoke DefaultHTTPErrorHandler, since we've probably already upgraded
		// the connection.
	}
}

func (s *Server) HandleMetrics() {
	for {
		s.mutex.Lock()
		rxConnections.Set(float64(len(s.clients)))
		if s.server {
			txConnections.Set(1)
		} else {
			txConnections.Set(0)
		}

		var userPuzzles int
		var puzzles = make(map[int64]bool)
		for _, client := range s.clients {
			for puzzle := range client.presence {
				puzzles[puzzle] = true
				userPuzzles += 1
			}
		}
		presencePuzzles.Set(float64(len(puzzles)))
		presenceUserPuzzles.Set(float64(userPuzzles))
		s.mutex.Unlock()
		time.Sleep(5 * time.Second)
	}
}
