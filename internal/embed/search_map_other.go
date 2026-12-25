//go:build !linux && !darwin

package embed

func mapSearchFile(_ string) ([]byte, func(), error) { return nil, nil, nil }
