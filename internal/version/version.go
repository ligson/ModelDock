// Package version contains the single product version used by ModelDock.
//
// Release builds replace Value with -ldflags. Keeping a usable default here
// also makes local development and source builds report a meaningful version.
package version

// Value is the semantic version without the leading "v".
var Value = "0.1.10"

// Tag returns the version in the format used by Git tags and GitHub Releases.
func Tag() string {
	if Value == "" {
		return "v0.0.0"
	}
	if Value[0] == 'v' {
		return Value
	}
	return "v" + Value
}
