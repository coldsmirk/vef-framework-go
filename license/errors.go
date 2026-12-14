package license

import "errors"

var (
	// ErrInvalidProduct reports a product declaration the framework cannot enforce.
	ErrInvalidProduct = errors.New("license: invalid product declaration")
	// ErrMalformed reports text that is not a license file.
	ErrMalformed = errors.New("license: malformed license file")
	// ErrSignatureInvalid reports a license whose signature does not verify.
	ErrSignatureInvalid = errors.New("license: signature verification failed")
	// ErrUnsupportedVersion reports a payload format this build cannot read.
	ErrUnsupportedVersion = errors.New("license: unsupported format version")
	// ErrInvalidLicense reports a signed payload missing required content.
	ErrInvalidLicense = errors.New("license: invalid license payload")
)
