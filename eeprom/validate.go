package eeprom

import (
	"errors"
	"regexp"
	"strings"
)

// ErrBadSerial: the requested serial is not 1 to 8 letters or digits.
var ErrBadSerial = errors.New("the serial must be 1 to 8 letters or digits")

// ErrBadText: a manufacturer or product text the EEPROM cannot hold safely.
var ErrBadText = errors.New("the text must be 1 to 24 characters: letters, digits, space, dot, dash or underscore")

var (
	serialPattern = regexp.MustCompile(`^[A-Za-z0-9]{1,8}$`)
	textPattern   = regexp.MustCompile(`^[A-Za-z0-9._-]([A-Za-z0-9 ._-]{0,22}[A-Za-z0-9._-])?$`)
)

// ValidSerial reports whether s can be written as a serial: 1 to 8 ASCII letters or digits. The EEPROM
// has room for much more, but every program that lists dongles keeps the short form (the
// ones sold with a serial use 8 digits), and nothing in it can be mistaken for a command-line option.
func ValidSerial(s string) bool { return serialPattern.MatchString(s) }

// ValidText reports whether s can be written as a manufacturer or product string: 1 to 24 ASCII
// letters, digits, spaces, dots, dashes or underscores, not starting or ending with a space. The three
// strings share 216 bytes of the EEPROM, stored as UTF-16: this length always fits.
func ValidText(s string) bool { return textPattern.MatchString(s) }

// sameSerial compares serials the way a person would: letter case does not make two dongles different.
func sameSerial(a, b string) bool { return strings.EqualFold(a, b) }
