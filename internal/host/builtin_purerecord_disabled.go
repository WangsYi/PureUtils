//go:build nopurerecord

package host

const purerecordCompiled = false

func builtinPureRecord() (PluginFactory, bool) {
	return PluginFactory{}, false
}
