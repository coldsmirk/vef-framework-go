package licensing

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coldsmirk/vef-framework-go/licensing"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// refreshInterval is how often a replica rereads the stored license and
// advances the clock watermark, which is how an import on one replica reaches
// the others without a cross-node event.
const refreshInterval = 5 * time.Minute

// service is the runtime license: it starts from the boot evaluation and
// replaces it wholesale on every refresh or import, so readers never see a
// half-updated license.
type service struct {
	boot    *Boot
	store   *store
	current atomic.Pointer[snapshot]
	clock   func() time.Time
}

func newService(boot *Boot, db orm.DB) *service {
	svc := &service{boot: boot, store: &store{db: db, product: boot.product.Code}, clock: time.Now}
	svc.current.Store(boot.snapshot)

	return svc
}

func (s *service) Status() licensing.Status {
	return s.current.Load().status(s.clock(), s.boot.assembled)
}

func (s *service) Allows(code string) bool {
	return s.current.Load().allows(code, s.clock())
}

func (s *service) AllowsPermission(token string) bool {
	return s.current.Load().allowsPermission(token, s.clock())
}

func (s *service) Limit(name string) (int64, bool) {
	return s.current.Load().limit(name, s.clock())
}

// granted lists the catalog items usable now, in code order.
func (s *service) granted() []string {
	granted := s.current.Load().granted(s.clock())

	codes := make([]string, 0, len(granted))
	for code := range granted {
		codes = append(codes, code)
	}

	slices.Sort(codes)

	return codes
}

// usable reports whether the license as a whole works now.
func (s *service) usable() bool {
	return s.current.Load().state(s.clock()).Usable()
}

// refresh rereads the stored license and advances the clock watermark. The
// evaluation reads the watermark from before this call, so a clock wound back
// cannot hide behind its own observation.
func (s *service) refresh(ctx context.Context) error {
	rec, err := s.store.load(ctx)
	if err != nil {
		return err
	}

	st := stored{}
	if rec != nil {
		st = rec.stored()
	}

	now := s.clock()
	s.current.Store(evaluate(s.boot.product, s.boot.catalog, s.boot.deploymentCode, st, now))

	return s.store.observe(ctx, now)
}

// refreshTask is the periodic job body. A failed refresh keeps the previous
// evaluation, whose expiries still resolve against the live clock.
func (s *service) refreshTask(ctx context.Context) {
	if err := s.refresh(orm.WithQuietSQLLog(ctx)); err != nil {
		logger.Errorf("Failed to refresh the license: %v", err)
	}
}

// importLicense admits content, stores it and switches to it at once on this
// replica; the others pick it up at their next refresh.
func (s *service) importLicense(ctx context.Context, content, importedBy string) (licensing.Status, error) {
	content = strings.TrimSpace(content)
	now := s.clock()

	lic, err := admit(s.boot.product, s.boot.deploymentCode, s.current.Load(), content, now)
	if err != nil {
		return licensing.Status{}, err
	}

	if err := s.store.saveContent(ctx, content, importedBy, now); err != nil {
		return licensing.Status{}, err
	}

	if err := s.refresh(ctx); err != nil {
		return licensing.Status{}, err
	}

	logger.Infof("Imported license %s for %s, issued to %s", lic.ID, lic.Product, lic.Licensee)

	return s.Status(), nil
}
