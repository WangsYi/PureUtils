//go:build nopureedit

package host

const pureeditCompiled = false

func builtinPureEdit() (PluginFactory, bool) {
	return PluginFactory{}, false
}
