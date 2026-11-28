//go:build !darwin

package app

func setDockVisible(bool, []byte) {}

func activateApp() {}
