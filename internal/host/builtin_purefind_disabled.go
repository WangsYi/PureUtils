//go:build nopurefind

package host

const purefindCompiled = false

func builtinPureFind() (PluginFactory, bool) {
	return PluginFactory{}, false
}

// RunFindHelper is a no-op when PureFind is excluded at build time.
func RunFindHelper([]string) (bool, int) {
	return false, 0
}
