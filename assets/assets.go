// Package assets holds the files that are embedded in the ai-box binary:
// Dockerfiles, the container entrypoint, the status script and prompts.
package assets

import "embed"

// FS contains the embedded assets. Paths are relative to this folder, for
// example "docker/base.Dockerfile".
//
//go:embed docker prompt
var FS embed.FS
