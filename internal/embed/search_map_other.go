//go:build !linux && !darwin

package embed

import "os"

func mapSearchFile(_ string) (*searchMapping, error)      { return nil, errSearchMappingUnavailable }
func searchChangeTime(_ os.FileInfo) (int64, int64, bool) { return 0, 0, false }
