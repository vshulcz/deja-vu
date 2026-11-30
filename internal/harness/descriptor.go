package harness

import "os"

// Descriptor binds a target name, its aliases, application-owned detection
// sentinels, and the declarative Specs it manages. Keeping AppSentinels separate
// from Spec.TargetPath ensures deja-created config files never make an absent
// harness look installed (#6016).
type Descriptor struct {
	Name         string
	Aliases      []string
	AppSentinels func() []string
	Specs        func() []Spec
}

// AppInstalled reports whether any application sentinel path returned by
// AppSentinels exists according to stat (defaulting to os.Stat when nil).
func (d Descriptor) AppInstalled(stat func(string) (os.FileInfo, error)) bool {
	if d.AppSentinels == nil {
		return false
	}
	if stat == nil {
		stat = os.Stat
	}
	for _, p := range d.AppSentinels() {
		if p == "" {
			continue
		}
		if _, err := stat(p); err == nil {
			return true
		}
	}
	return false
}
