//go:build !unix

package main

func lockData(string) (unlock func(), err error) { return func() {}, nil }
