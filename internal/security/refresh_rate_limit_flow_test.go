package security_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"
	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/event"
	"github.com/coldsmirk/vef-framework-go/internal/apptest"
	"github.com/coldsmirk/vef-framework-go/password"
	"github.com/coldsmirk/vef-framework-go/security"
)

// RefreshRateLimitFlowTestSuite refreshes the sessions of two users that share
// one client address, the way a proxy, a NAT gateway or two browser tabs do. A
// refresh is anonymous, so the limiter counts them together, and a client whose
// refresh is refused has to log in again.
type RefreshRateLimitFlowTestSuite struct {
	apptest.Suite

	refreshRateLimit int
	expectedStatuses []int
}

func (s *RefreshRateLimitFlowTestSuite) SetupSuite() {
	hashed, err := password.NewBcryptEncoder().Encode("password123")
	s.Require().NoError(err, "The test password should hash")

	userLoader := new(MockUserLoader)
	for _, username := range []string{"alice", "bob"} {
		user := security.NewUser(username, username)
		userLoader.On("LoadByUsername", mock.Anything, username).Return(user, hashed, nil).Maybe()
		userLoader.On("LoadByID", mock.Anything, username).Return(user, nil).Maybe()
	}

	publisher := new(MockPublisher)
	publisher.On("Publish", mock.Anything).Maybe()

	s.SetupApp(
		fx.Supply(fx.Annotate(userLoader, fx.As(new(security.UserLoader)))),
		fx.Replace(
			fx.Annotate(publisher, fx.As(new(event.Bus))),
			&config.SecurityConfig{
				Secret:           testJWTSecret,
				TokenExpires:     24 * time.Hour,
				RefreshNotBefore: time.Millisecond,
				LoginRateLimit:   1000,
				RefreshRateLimit: s.refreshRateLimit,
			},
		),
	)
}

func (s *RefreshRateLimitFlowTestSuite) TearDownSuite() {
	s.TearDownApp()
}

// refreshStatus logs username in and returns the status its refresh answers.
func (s *RefreshRateLimitFlowTestSuite) refreshStatus(username string) int {
	login := s.MakeRPCRequest(api.Request{
		Resource: "security/auth",
		Action:   "login",
		Version:  "v1",
		Params: map[string]any{
			"type":        security.AuthTypePassword,
			"principal":   username,
			"credentials": "password123",
		},
	})
	s.Require().Equal(http.StatusOK, login.StatusCode, "Login should answer HTTP 200")

	tokens := s.ReadDataAsMap(s.ReadDataAsMap(s.ReadResult(login).Data)["tokens"])

	return s.MakeRPCRequest(api.Request{
		Resource: "security/auth",
		Action:   "refresh",
		Version:  "v1",
		Params:   map[string]any{"refreshToken": tokens["refreshToken"]},
	}).StatusCode
}

func (s *RefreshRateLimitFlowTestSuite) TestUsersBehindOneAddress() {
	statuses := []int{s.refreshStatus("alice"), s.refreshStatus("bob")}

	s.Equal(s.expectedStatuses, statuses, "Refreshes from one address should share the configured budget")
}

func TestRefreshRateLimitFlow(t *testing.T) {
	t.Run("DefaultAdmitsEveryUser", func(t *testing.T) {
		suite.Run(t, &RefreshRateLimitFlowTestSuite{
			expectedStatuses: []int{http.StatusOK, http.StatusOK},
		})
	})

	t.Run("ConfiguredLimitApplies", func(t *testing.T) {
		suite.Run(t, &RefreshRateLimitFlowTestSuite{
			refreshRateLimit: 1,
			expectedStatuses: []int{http.StatusOK, http.StatusTooManyRequests},
		})
	})
}
