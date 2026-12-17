module github.com/Update-Prompt/usage-sdk-go

// The oldest Go this library supports, so apps on older versions can use it.
// Builds and CI use the toolchain below.
go 1.24

toolchain go1.27.5

// v0.1.0 has no memory limit, sends the key over plain http and follows
// redirects; v0.2.0 fixes them
retract v0.1.0
