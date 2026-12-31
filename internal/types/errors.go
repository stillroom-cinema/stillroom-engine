package types

import "errors"

var (
	ErrDuplicateEmail     = errors.New("user with this email already exisits")
	ErrDuplicateUsername  = errors.New("username is already taken")
	ErrInvalidCredentials = errors.New("invalid identifier or password")
)

var (
	ErrFailedToGetRefreshToken = errors.New("failed to generate refresh token")
	ErrInvalidRefreshToken     = errors.New("invalid refresh token")
)

var (
	ErrDuplicateSlug = errors.New("slug already exists")
	ErrDuplicateName = errors.New("name already exists")
)

var (
	ErrInvalidGenre  = errors.New("invalid genre")
	ErrGenreNotFound = errors.New("genre not found")
)

var (
	ErrVideoNotFound = errors.New("video not found")
)

var (
	ErrVideoAlreadyPublished = errors.New("video already published")
	ErrVideoNotPublished     = errors.New("video not ready yet.")
)

var (
	ErrInvalidFileSize     = errors.New("invalid file size")
	ErrInvalidUploadId     = errors.New("invalid upload id")
	ErrInvalidPartNumber   = errors.New("invalid part number")
	ErrDuplicatePartNumber = errors.New("duplicate part number")
)

var (
	ErrJobNotFound       = errors.New("job not found or not in processing state")
	ErrJobOwnershipLost  = errors.New("job ownership lost")
	ErrTaskOwnershipLost = errors.New("task ownership lost")
)

var (
	ErrTransientMedia = errors.New("transient media error")
	ErrPermanentMedia = errors.New("permanent media error")
)

// Automated admin creation error
var (
	ErrAdminAlreadyExists = errors.New("Admin already exists")
	ErrLastAdmin          = errors.New("last admin")
)
