package aws

import (
	"errors"
	"regexp"
)

// profileNameRE is the profile names ferrybox writes or passes on.
var profileNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@+-]*$`)

// ValidProfileName checks a profile name ferrybox writes or passes on.
func ValidProfileName(name string) error {
	if !profileNameRE.MatchString(name) {
		return errors.New("AWS profile " + name + ": start with a letter or digit; then letters, digits and - _ . @ +")
	}
	return nil
}
