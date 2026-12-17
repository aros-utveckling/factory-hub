package version

// Version and Commit are injected at build time via -ldflags.
// Local builds: Version="dev", Commit=git-hash[-dirty].
// Tagged releases: Version=n.n.n.b, Commit=git-short-hash.
var Version = "dev"
var Commit = "unknown"
