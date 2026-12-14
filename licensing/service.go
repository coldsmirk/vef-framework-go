package licensing

// Service answers what the running deployment is licensed for. It is
// injectable once the license module is assembled, and every answer reflects
// the license as of the call: an expiry takes effect when it passes, an import
// on any replica within the refresh interval.
type Service interface {
	// Status reports the license and each of its grants as of now.
	Status() Status
	// Allows reports whether the catalog item is licensed and usable now. A code
	// the catalog does not declare is never allowed.
	Allows(code string) bool
	// AllowsPermission reports whether the permission token may be used under the
	// license. A token no catalog item owns is not license-controlled and is
	// always allowed; filter menus and permission lists with it.
	AllowsPermission(token string) bool
	// Limit returns a numeric limit the license carries, and whether it carries
	// one. It reports false while the license is not usable.
	Limit(name string) (int64, bool)
}
