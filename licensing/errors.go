package licensing

import "errors"

var (
	// ErrInvalidProduct reports a product declaration the framework cannot enforce.
	ErrInvalidProduct = errors.New("licensing: invalid product declaration")
	// ErrMalformed reports text that is not a license file.
	ErrMalformed = errors.New("licensing: malformed license file")
	// ErrSignatureInvalid reports a license whose signature does not verify.
	ErrSignatureInvalid = errors.New("licensing: signature verification failed")
	// ErrUnsupportedVersion reports a payload format this build cannot read.
	ErrUnsupportedVersion = errors.New("licensing: unsupported format version")
	// ErrInvalidLicense reports a signed payload missing required content.
	ErrInvalidLicense = errors.New("licensing: invalid license payload")
)
