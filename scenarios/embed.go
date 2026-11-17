// Package scenarios holds the built-in agent scenarios of this build, so that
// a service can offer them from whatever directory it runs in.
package scenarios

import "embed"

// BuiltIn holds the built-in scenarios as built-in/<name>.yaml, the path they
// have below a scenario directory.
//
//go:embed built-in/*.yaml
var BuiltIn embed.FS
