package timeline

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// errWindowsFolderCharacter refuses a case name with a character that Windows
// does not allow in folder names.
var errWindowsFolderCharacter = errors.New(`case name must not contain any of < > : " | ? * (Windows does not allow them in folder names)`)

// ValidateCaseName checks that name can name a case directory directly below
// a cases directory. Every case name must pass it, also the name of an
// existing case; ValidateNewCaseName adds the rules for a case that is about to
// be created.
func ValidateCaseName(name string) error {
	if name == "" {
		return fmt.Errorf("case name is required")
	}
	if name != strings.TrimSpace(name) {
		return fmt.Errorf("case name must not start or end with whitespace")
	}
	if len(name) > 128 {
		return fmt.Errorf("case name must be 128 characters or fewer")
	}
	if name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return fmt.Errorf("case name must not be a relative or hidden path")
	}
	// On Windows a letter and a colon at the start, as in "a:b", name a drive.
	// The colon is what no folder name may have, not a path separator.
	if filepath.VolumeName(name) != "" && !strings.ContainsAny(name, `/\`) {
		return errWindowsFolderCharacter
	}
	if filepath.IsAbs(name) || filepath.Clean(name) != filepath.Base(name) || strings.ContainsAny(name, `/\\`) {
		return fmt.Errorf("case name must not contain path separators")
	}
	for _, character := range name {
		if character < 0x20 || character == 0x7f {
			return fmt.Errorf("case name must not contain control characters")
		}
	}
	return nil
}

// windowsReservedNames are the device names Windows reserves in every
// directory, also when followed by an extension.
var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM0": true, "COM1": true, "COM2": true, "COM3": true, "COM4": true,
	"COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"COM¹": true, "COM²": true, "COM³": true,
	"LPT0": true, "LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true,
	"LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	"LPT¹": true, "LPT²": true, "LPT³": true,
}

// ValidateNewCaseName checks the name of a case that is about to be created.
// Besides ValidateCaseName it applies the Windows folder naming rules on every
// platform, so that a case folder can be copied to and opened on any analyst
// system. Existing cases are resolved with ValidateCaseName alone and stay
// available whatever their name.
func ValidateNewCaseName(name string) error {
	if err := ValidateCaseName(name); err != nil {
		return err
	}
	if strings.ContainsAny(name, `<>:"|?*`) {
		return errWindowsFolderCharacter
	}
	// The query engine reads a case's evidence through a file pattern, in
	// which [ and ] enclose a set of characters. The engine escapes them, but
	// an older version would read another case instead.
	if strings.ContainsAny(name, "[]") {
		return fmt.Errorf("case name must not contain [ or ] (they would make it a file pattern)")
	}
	// The engine also reads a folder named key=value as a column with that
	// value; it refuses to open such a case when the key names a column.
	if strings.Contains(name, "=") {
		return fmt.Errorf("case name must not contain = (the query engine would read the folder as a column)")
	}
	if strings.HasSuffix(name, ".") {
		return fmt.Errorf("case name must not end with a period (Windows removes it from folder names)")
	}
	stem, _, _ := strings.Cut(name, ".")
	if windowsReservedNames[strings.ToUpper(strings.TrimRight(stem, " "))] {
		return fmt.Errorf("case name %q is a device name reserved by Windows", name)
	}
	return nil
}
