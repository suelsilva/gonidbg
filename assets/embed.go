// Package assets carries the bundled Android sysroots (AOSP API 23 bionic,
// zoneinfo and the synthetic /proc and property files, and the libraries of API
// 34, see SOURCES.md) inside the binary, so a
// program built on gonidbg runs without an assets/ directory next to it.
//
// The emulator prefers an assets/ directory on disk when it finds one and only
// falls back to this copy, which it unpacks once into the user cache directory.
package assets

import "embed"

// FS holds the tree rooted at "android". The all: prefix keeps the files whose
// names begin with an underscore (dev/__properties__), which a plain pattern
// would leave out.
//
//go:embed all:android
var FS embed.FS

// Devices holds descriptions of devices (emulator.KnownDevice), under "devices".
//
//go:embed devices
var Devices embed.FS

// Systems holds what the system of each device of Devices has in some directories, under
// "systems": see internal/systems.
//
//go:embed systems
var Systems embed.FS

// Sensors holds the lists of those of devices that have no description in Devices.
//
//go:embed sensors
var Sensors embed.FS

// Licenses holds the notices of the bundled libraries, under "licenses". They have to
// go wherever the libraries do, and these go inside of every binary.
//
//go:embed licenses
var Licenses embed.FS
