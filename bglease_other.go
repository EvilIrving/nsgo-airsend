//go:build !ios

package main

type noopBackgroundLease struct{}

func newPlatformBackgroundLease() *noopBackgroundLease { return &noopBackgroundLease{} }
func (*noopBackgroundLease) Acquire(func())            {}
func (*noopBackgroundLease) Release()                  {}
