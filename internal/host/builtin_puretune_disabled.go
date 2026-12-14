//go:build nopuretune

package host

const puretuneCompiled = false

func builtinPureTune() (PluginFactory, bool) {
	return PluginFactory{}, false
}

// RunTuneHelper is a no-op when PureTune is excluded at build time.
func RunTuneHelper([]string) (bool, int) {
	return false, 0
}
