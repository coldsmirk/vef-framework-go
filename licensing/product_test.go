package licensing

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sampleProduct(t *testing.T) Product {
	t.Helper()

	_, verifier := newKeyPair(t)

	return Product{
		Code:     "smp",
		Name:     "Hospital Management",
		Verifier: verifier,
		Catalog: []Item{
			{Code: "medical_affairs", Name: "Medical Affairs", Children: []Item{
				{Code: "mqm", Name: "Quality"},
				{Code: "sch", Name: "Scheduling"},
			}},
			{Code: "scp", Name: "Documents"},
		},
	}
}

func TestProductValidate(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Product)
		valid  bool
	}{
		{"Valid", func(*Product) {}, true},
		{"EmptyCatalog", func(p *Product) { p.Catalog = nil }, true},
		{"MalformedCode", func(p *Product) { p.Code = "smp-server" }, false},
		{"EmptyCode", func(p *Product) { p.Code = "" }, false},
		{"NoName", func(p *Product) { p.Name = "" }, false},
		{"NoVerifier", func(p *Product) { p.Verifier = nil }, false},
		{"MalformedItemCode", func(p *Product) { p.Catalog[1].Code = "scp/doc" }, false},
		{"UnnamedItem", func(p *Product) { p.Catalog[1].Name = "" }, false},
		{"DuplicateAcrossLevels", func(p *Product) { p.Catalog[1].Code = "sch" }, false},
		{"MalformedNestedCode", func(p *Product) { p.Catalog[0].Children[0].Code = ".mqm" }, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			product := sampleProduct(t)
			tt.mutate(&product)

			err := product.Validate()
			if tt.valid {
				require.NoError(t, err, "The declaration should be valid")

				return
			}

			require.ErrorIs(t, err, ErrInvalidProduct, "Validate should refuse the declaration")
		})
	}
}

func TestProductEffectivePeriods(t *testing.T) {
	t.Run("Defaults", func(t *testing.T) {
		var product Product
		assert.Equal(t, DefaultReminderPeriod, product.EffectiveReminderPeriod(), "Zero should mean the default reminder period")
		assert.Equal(t, DefaultGracePeriod, product.EffectiveGracePeriod(), "Zero should mean the default grace period")
	})

	t.Run("Overrides", func(t *testing.T) {
		product := Product{ReminderPeriod: 7 * 24 * time.Hour, GracePeriod: time.Hour}
		assert.Equal(t, 7*24*time.Hour, product.EffectiveReminderPeriod(), "A positive reminder period should win")
		assert.Equal(t, time.Hour, product.EffectiveGracePeriod(), "A positive grace period should win")
	})

	t.Run("NegativeMeansDefault", func(t *testing.T) {
		product := Product{ReminderPeriod: -time.Hour, GracePeriod: -time.Hour}
		assert.Equal(t, DefaultReminderPeriod, product.EffectiveReminderPeriod(), "A negative reminder period should fall back")
		assert.Equal(t, DefaultGracePeriod, product.EffectiveGracePeriod(), "A negative grace period should fall back")
	})
}
