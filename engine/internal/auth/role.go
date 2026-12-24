package auth

// Role says what a login may do.
type Role string

const (
	Admin  Role = "admin"
	Viewer Role = "viewer" // sees everything, and changes nothing
)
