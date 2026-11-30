//go:build windows

package pureimage

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"

	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
)

const (
	// ProgID is the HKCU ProgID registered for PureUtils's PureImage viewer module.
	ProgID           = "PureUtils.Image"
	AppDisplayName   = "PureImage"
	CapabilitiesPath = `Software\PureUtils\PureImage\Capabilities`
	DefaultAppsURI   = "ms-settings:defaultapps?registeredAppUser=PureImage"
	DropTargetCLSID  = platform.PureImageDropTargetCLSID

	shcneAssocChanged = 0x08000000
)

var procSHChangeNotify = shell32.NewProc("SHChangeNotify")

func notifyAssocChanged() {
	_, _, _ = procSHChangeNotify.Call(shcneAssocChanged, 0, 0, 0)
}

func assocIconValue(exe string) string {
	dir := filepath.Dir(exe)
	ico := filepath.Join(dir, "resources", "image.ico")
	if _, err := os.Stat(ico); err == nil {
		return ico + ",0"
	}
	return exe + ",0"
}

// RegisterFileAssoc registers PureUtils.Image for all supported image extensions in HKCU.
func RegisterFileAssoc() error {
	cleanupLegacyImageAssoc()

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.Abs(exe)
	iconVal := assocIconValue(exe)

	root := registry.CURRENT_USER
	progPath := `Software\Classes\` + ProgID
	key, _, err := registry.CreateKey(root, progPath, registry.ALL_ACCESS)
	if err != nil {
		return err
	}
	defer key.Close()
	if err := key.SetStringValue("", AppDisplayName); err != nil {
		return err
	}
	if err := key.SetStringValue("FriendlyTypeName", AppDisplayName); err != nil {
		return err
	}

	iconKey, _, err := registry.CreateKey(root, progPath+`\DefaultIcon`, registry.ALL_ACCESS)
	if err == nil {
		_ = iconKey.SetStringValue("", iconVal)
		iconKey.Close()
	}

	cmdKey, _, err := registry.CreateKey(root, progPath+`\shell\open\command`, registry.ALL_ACCESS)
	if err != nil {
		return err
	}
	defer cmdKey.Close()
	if err := cmdKey.SetStringValue("", `"`+exe+`" --view "%1"`); err != nil {
		return err
	}

	appKey, _, err := registry.CreateKey(root, progPath+`\Application`, registry.ALL_ACCESS)
	if err == nil {
		_ = appKey.SetStringValue("ApplicationName", AppDisplayName)
		_ = appKey.SetStringValue("ApplicationIcon", iconVal)
		appKey.Close()
	}

	for _, ext := range ImageExtList {
		keyPath := `Software\Classes\.` + ext + `\OpenWithProgids`
		k, _, err := registry.CreateKey(root, keyPath, registry.ALL_ACCESS)
		if err != nil {
			continue
		}
		_ = k.SetStringValue(ProgID, "")
		k.Close()
	}
	if err := registerApplicationEntry(exe, iconVal); err != nil {
		return err
	}
	if err := registerDropTarget(exe); err != nil {
		return err
	}
	if err := registerCapabilities(exe, iconVal); err != nil {
		return err
	}
	notifyAssocChanged()
	return nil
}

func registerApplicationEntry(exe, iconVal string) error {
	root := registry.CURRENT_USER
	appSubkey := `Software\Classes\Applications\` + filepath.Base(exe)
	appKey, _, err := registry.CreateKey(root, appSubkey, registry.ALL_ACCESS)
	if err != nil {
		return err
	}
	_ = appKey.SetStringValue("FriendlyAppName", "PureUtils")
	appKey.Close()

	if diKey, _, err := registry.CreateKey(root, appSubkey+`\DefaultIcon`, registry.ALL_ACCESS); err == nil {
		_ = diKey.SetStringValue("", iconVal)
		diKey.Close()
	}
	cmdKey, _, err := registry.CreateKey(root, appSubkey+`\shell\open\command`, registry.ALL_ACCESS)
	if err != nil {
		return err
	}
	if err := cmdKey.SetStringValue("", `"`+exe+`" --view "%1"`); err != nil {
		cmdKey.Close()
		return err
	}
	cmdKey.Close()

	stKey, _, err := registry.CreateKey(root, appSubkey+`\SupportedTypes`, registry.ALL_ACCESS)
	if err != nil {
		return err
	}
	defer stKey.Close()
	for _, ext := range ImageExtList {
		if err := stKey.SetStringValue("."+ext, ""); err != nil {
			return err
		}
	}
	return nil
}

func registerCapabilities(exe, iconVal string) error {
	root := registry.CURRENT_USER
	key, _, err := registry.CreateKey(root, CapabilitiesPath, registry.ALL_ACCESS)
	if err != nil {
		return err
	}
	defer key.Close()
	if err := key.SetStringValue("ApplicationName", AppDisplayName); err != nil {
		return err
	}
	if err := key.SetStringValue("ApplicationIcon", iconVal); err != nil {
		return err
	}
	if err := key.SetStringValue("ApplicationDescription", i18n.S("PureImage 高性能看图", "PureImage Fast Image Viewer")); err != nil {
		return err
	}

	faKey, _, err := registry.CreateKey(root, CapabilitiesPath+`\FileAssociations`, registry.ALL_ACCESS)
	if err != nil {
		return err
	}
	defer faKey.Close()
	for _, ext := range ImageExtList {
		if err := faKey.SetStringValue("."+ext, ProgID); err != nil {
			return err
		}
	}

	regKey, _, err := registry.CreateKey(root, `Software\RegisteredApplications`, registry.ALL_ACCESS)
	if err != nil {
		return err
	}
	defer regKey.Close()
	return regKey.SetStringValue(AppDisplayName, CapabilitiesPath)
}

// UnregisterFileAssoc removes the HKCU file associations and Capabilities entries.
func UnregisterFileAssoc() error {
	root := registry.CURRENT_USER
	for _, ext := range ImageExtList {
		keyPath := `Software\Classes\.` + ext + `\OpenWithProgids`
		if k, err := registry.OpenKey(root, keyPath, registry.SET_VALUE); err == nil {
			_ = k.DeleteValue(ProgID)
			k.Close()
		}
	}
	if regKey, err := registry.OpenKey(root, `Software\RegisteredApplications`, registry.SET_VALUE); err == nil {
		_ = regKey.DeleteValue(AppDisplayName)
		regKey.Close()
	}
	deleteRegistryTree(root, `Software\Classes\`+ProgID)
	deleteRegistryTree(root, `Software\PureUtils\PureImage`)
	deleteRegistryTree(root, `Software\Classes\CLSID\`+DropTargetCLSID)
	deleteRegistryTree(root, `Software\Classes\Applications\PureUtils.exe\shell\open\DropTarget`)
	removeImageSupportedTypes(root, `Software\Classes\Applications\PureUtils.exe`)
	if exe, err := os.Executable(); err == nil {
		if base := filepath.Base(exe); base != "" && !strings.EqualFold(base, "PureUtils.exe") {
			deleteRegistryTree(root, `Software\Classes\Applications\`+base+`\shell\open\DropTarget`)
			removeImageSupportedTypes(root, `Software\Classes\Applications\`+base)
		}
	}
	cleanupLegacyImageAssoc()
	notifyAssocChanged()
	return nil
}

func dropTargetServerCommand(exe string) string {
	return `"` + exe + `" --background --com-server`
}

func registerDropTarget(exe string) error {
	root := registry.CURRENT_USER
	for _, sub := range []string{
		`Software\Classes\` + ProgID + `\shell\open\DropTarget`,
		`Software\Classes\Applications\` + filepath.Base(exe) + `\shell\open\DropTarget`,
	} {
		k, _, err := registry.CreateKey(root, sub, registry.ALL_ACCESS)
		if err != nil {
			return err
		}
		setErr := k.SetStringValue("CLSID", DropTargetCLSID)
		k.Close()
		if setErr != nil {
			return setErr
		}
	}

	clsidPath := `Software\Classes\CLSID\` + DropTargetCLSID
	ck, _, err := registry.CreateKey(root, clsidPath, registry.ALL_ACCESS)
	if err != nil {
		return err
	}
	if err := ck.SetStringValue("", "PureImage Shell DropTarget"); err != nil {
		ck.Close()
		return err
	}
	ck.Close()

	lk, _, err := registry.CreateKey(root, clsidPath+`\LocalServer32`, registry.ALL_ACCESS)
	if err != nil {
		return err
	}
	defer lk.Close()
	return lk.SetStringValue("", dropTargetServerCommand(exe))
}

func registryStringEquals(subkey, valueName, want string, fold bool) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, subkey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	got, _, err := k.GetStringValue(valueName)
	if err != nil {
		return false
	}
	if fold {
		return strings.EqualFold(strings.TrimSpace(got), strings.TrimSpace(want))
	}
	return strings.TrimSpace(got) == strings.TrimSpace(want)
}

// SyncDropTargetAssoc silently backfills or updates HKCU DropTarget + LocalServer32
// entries when PureImage file associations are already registered.
func SyncDropTargetAssoc() {
	if !FileAssocRegistered() {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	wantCmd := dropTargetServerCommand(exe)
	if registryStringEquals(`Software\Classes\`+ProgID+`\shell\open\DropTarget`, "CLSID", DropTargetCLSID, true) &&
		registryStringEquals(`Software\Classes\Applications\`+filepath.Base(exe)+`\shell\open\DropTarget`, "CLSID", DropTargetCLSID, true) &&
		registryStringEquals(`Software\Classes\CLSID\`+DropTargetCLSID+`\LocalServer32`, "", wantCmd, true) {
		return
	}
	if err := registerDropTarget(exe); err == nil {
		notifyAssocChanged()
	}
}

func removeImageSupportedTypes(root registry.Key, appKey string) {
	k, err := registry.OpenKey(root, appKey+`\SupportedTypes`, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return
	}
	for _, ext := range ImageExtList {
		_ = k.DeleteValue("." + ext)
	}
	left, _ := k.ReadValueNames(-1)
	k.Close()
	if len(left) == 0 {
		deleteRegistryTree(root, appKey)
	}
}

func cleanupLegacyImageAssoc() {
	root := registry.CURRENT_USER
	for _, ext := range ImageExtList {
		keyPath := `Software\Classes\.` + ext + `\OpenWithProgids`
		if k, err := registry.OpenKey(root, keyPath, registry.SET_VALUE); err == nil {
			_ = k.DeleteValue("ShotClip.FreeImage")
			_ = k.DeleteValue("ynm3000.Image")
			k.Close()
		}
	}
	if regKey, err := registry.OpenKey(root, `Software\RegisteredApplications`, registry.SET_VALUE); err == nil {
		_ = regKey.DeleteValue("ShotClip FreeImage")
		_ = regKey.DeleteValue("ynm3000 Image")
		regKey.Close()
	}
	deleteRegistryTree(root, `Software\Classes\ShotClip.FreeImage`)
	deleteRegistryTree(root, `Software\ShotClip\FreeImage`)
	deleteRegistryTree(root, `Software\Classes\Applications\ShotClip.exe`)
	deleteRegistryTree(root, `Software\Classes\ynm3000.Image`)
	deleteRegistryTree(root, `Software\ynm3000\Image`)
	removeImageSupportedTypes(root, `Software\Classes\Applications\ynm3000.exe`)
}

func deleteRegistryTree(root registry.Key, subkey string) {
	k, err := registry.OpenKey(root, subkey, registry.ENUMERATE_SUB_KEYS|registry.SET_VALUE)
	if err == nil {
		names, _ := k.ReadSubKeyNames(-1)
		k.Close()
		for _, n := range names {
			deleteRegistryTree(root, subkey+`\`+n)
		}
	}
	_ = registry.DeleteKey(root, subkey)
}

// FileAssocRegistered reports whether HKCU associations point to the current executable.
func FileAssocRegistered() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	exe, _ = filepath.Abs(exe)

	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Classes\`+ProgID+`\shell\open\command`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue("")
	lv := strings.ToLower(v)
	if err != nil || !strings.Contains(lv, strings.ToLower(exe)) || !strings.Contains(lv, "--view") {
		return false
	}

	regKey, err := registry.OpenKey(registry.CURRENT_USER, `Software\RegisteredApplications`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer regKey.Close()
	capPath, _, err := regKey.GetStringValue(AppDisplayName)
	if err != nil || !strings.EqualFold(capPath, CapabilitiesPath) {
		return false
	}

	faKey, err := registry.OpenKey(registry.CURRENT_USER, CapabilitiesPath+`\FileAssociations`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer faKey.Close()
	if _, _, err = faKey.GetStringValue(".jpg"); err != nil {
		return false
	}

	appCmdKey, err := registry.OpenKey(registry.CURRENT_USER, `Software\Classes\Applications\`+filepath.Base(exe)+`\shell\open\command`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer appCmdKey.Close()
	appCmd, _, err := appCmdKey.GetStringValue("")
	lAppCmd := strings.ToLower(appCmd)
	return err == nil && strings.Contains(lAppCmd, strings.ToLower(exe)) && strings.Contains(lAppCmd, "--view")
}
