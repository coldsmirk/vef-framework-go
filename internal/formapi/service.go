package formapi

import (
	"context"
	"strings"
	"sync"

	"github.com/coldsmirk/go-collections"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/internal/apidesc"
	ilogx "github.com/coldsmirk/vef-framework-go/internal/logx"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/page"
	"github.com/coldsmirk/vef-framework-go/result"
)

var logger = ilogx.Named("formapi")

type service struct {
	mu        sync.RWMutex
	inspector api.EngineInspector
	catalog   *apidesc.Catalog
}

func newService() *service {
	return new(service)
}

// bindInspector attaches the API engine inspector after the engine has finished
// collecting all resources, avoiding a constructor-time cycle with api.Engine.
func (s *service) bindInspector(inspector api.EngineInspector) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.inspector = inspector
	s.catalog = nil
}

// descriptorCatalog lazily builds and caches the immutable apidesc.Catalog once
// on first use. Safe for concurrent callers.
func (s *service) descriptorCatalog() (*apidesc.Catalog, error) {
	s.mu.RLock()
	catalog := s.catalog
	s.mu.RUnlock()

	if catalog != nil {
		return catalog, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.catalog != nil {
		return s.catalog, nil
	}

	if s.inspector == nil {
		return nil, ErrInspectorNotBound
	}

	s.catalog = apidesc.Describe(s.inspector.Operations())

	return s.catalog, nil
}

func (s *service) validateForSave(ctx context.Context, tx orm.DB, entry *Entry, excludeID string) error {
	catalog, err := s.descriptorCatalog()
	if err != nil {
		return err
	}

	if err := validateEntry(catalog, entry); err != nil {
		return err
	}

	exists, err := tx.NewSelect().
		Model((*Entry)(nil)).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("resource", entry.Resource).
				Equals("action", entry.Action).
				Equals("version", entry.Version)

			if excludeID != "" {
				cb.NotEquals("id", excludeID)
			}
		}).
		Exists(ctx)
	if err != nil {
		return err
	}

	if exists {
		return ErrAlreadyExists
	}

	return nil
}

func (s *service) enrichEntries(entries []Entry) []EntryListItem {
	catalog, err := s.descriptorCatalog()
	if err != nil {
		logger.Errorf("Failed to build API descriptor catalog: %v", err)
	}

	items := make([]EntryListItem, len(entries))
	for i, entry := range entries {
		res := resolveEntry(catalog, entry)

		item := EntryListItem{
			Entry:  entry,
			Status: res.status,
		}
		if res.op != nil {
			item.Permission = res.op.Permission
		}

		items[i] = item
	}

	return items
}

func (s *service) listCandidates(
	ctx context.Context,
	db orm.DB,
	pageable page.Pageable,
	keyword string,
) (page.Page[CandidateOperation], error) {
	pageable.Normalize(page.DefaultPageSize)

	catalog, err := s.descriptorCatalog()
	if err != nil {
		return page.Page[CandidateOperation]{}, err
	}

	registered, err := loadRegisteredIdentifiers(ctx, db)
	if err != nil {
		return page.Page[CandidateOperation]{}, err
	}

	needle := strings.ToLower(strings.TrimSpace(keyword))
	candidates := make([]CandidateOperation, 0)

	for _, op := range catalog.Operations() {
		if !isCatalogableOperation(op) {
			continue
		}

		if registered.Contains(op.Identifier) {
			continue
		}

		if needle != "" && !matchesCandidateKeyword(op, needle) {
			continue
		}

		candidates = append(candidates, CandidateOperation{
			Resource:       op.Resource,
			Action:         op.Action,
			Version:        op.Version,
			Permission:     op.Permission,
			ResultDeclared: op.Result != nil,
		})
	}

	total := int64(len(candidates))

	offset := pageable.Offset()
	if offset >= len(candidates) {
		return page.New(pageable, total, make([]CandidateOperation, 0)), nil
	}

	end := min(offset+pageable.Size, len(candidates))

	return page.New(pageable, total, candidates[offset:end]), nil
}

func (s *service) describeOperation(resource, action, version string) (OperationDescription, error) {
	catalog, err := s.descriptorCatalog()
	if err != nil {
		return OperationDescription{}, err
	}

	op := lookupOperation(catalog, resource, action, version)
	if op == nil {
		return OperationDescription{}, ErrOperationNotFound
	}

	return describeOperation(catalog, op), nil
}

func (s *service) findCatalog(ctx context.Context, db orm.DB) ([]CatalogAPI, error) {
	catalog, err := s.descriptorCatalog()
	if err != nil {
		return nil, err
	}

	var entries []Entry
	if err := db.NewSelect().
		Model(&entries).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("is_enabled", true)
		}).
		OrderBy("group_name", "sort_order", "label", "id").
		Scan(ctx); err != nil {
		return nil, err
	}

	items := make([]CatalogAPI, 0, len(entries))
	for _, entry := range entries {
		item, ok := deriveCatalogAPI(catalog, entry)
		if !ok {
			continue
		}

		items = append(items, item)
	}

	return items, nil
}

func (s *service) toggleEnabled(ctx context.Context, db orm.DB, id string, isEnabled bool) error {
	var entry Entry
	if err := db.NewSelect().
		Model(&entry).
		Where(func(cb orm.ConditionBuilder) {
			cb.PKEquals(id)
		}).
		Scan(ctx); err != nil {
		if result.IsRecordNotFound(err) {
			return result.ErrRecordNotFound
		}

		return err
	}

	if isEnabled {
		catalog, err := s.descriptorCatalog()
		if err != nil {
			return err
		}

		res := resolveEntry(catalog, entry)
		switch res.status {
		case StatusOperationMissing, StatusNotReadOnly:
			return catalogEligibilityError(res.op)
		case StatusOK, StatusParamsStale:
		}
	}

	if entry.IsEnabled == isEnabled {
		return nil
	}

	updateResult, err := db.NewUpdate().
		Model((*Entry)(nil)).
		Set("is_enabled", isEnabled).
		Where(func(cb orm.ConditionBuilder) {
			cb.PKEquals(id)
		}).
		Exec(ctx)
	if err != nil {
		return err
	}

	affected, err := updateResult.RowsAffected()
	if err != nil {
		return err
	}

	if affected == 0 {
		return result.ErrRecordNotFound
	}

	return nil
}

func loadRegisteredIdentifiers(ctx context.Context, db orm.DB) (collections.Set[api.Identifier], error) {
	var entries []Entry
	if err := db.NewSelect().
		Model(&entries).
		Select("resource", "action", "version").
		Scan(ctx); err != nil {
		return nil, err
	}

	ids := collections.NewHashSet[api.Identifier]()
	for _, entry := range entries {
		ids.Add(api.Identifier{
			Resource: entry.Resource,
			Action:   entry.Action,
			Version:  normalizeVersion(entry.Version),
		})
	}

	return ids, nil
}

func matchesCandidateKeyword(op *apidesc.Operation, needle string) bool {
	if strings.Contains(strings.ToLower(op.Resource), needle) {
		return true
	}

	if strings.Contains(strings.ToLower(op.Action), needle) {
		return true
	}

	return strings.Contains(strings.ToLower(op.Resource+"."+op.Action), needle)
}
