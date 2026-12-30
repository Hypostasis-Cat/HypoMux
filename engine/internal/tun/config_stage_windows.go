//go:build windows

package tun

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/fileintegrity"
	"golang.org/x/sys/windows"
)

const trustedConfigDirectorySDDL = "O:BAD:P(A;OICI;GA;;;SY)(A;OICI;GA;;;BA)"

func checkLocalConfigPath(path string) error {
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || volume[1] != ':' || !filepath.IsAbs(path) || !filepath.IsLocal(path[3:]) {
		return errors.New("TUN input requires a local drive path")
	}
	root, err := windows.UTF16PtrFromString(path[:3])
	if err != nil || windows.GetDriveType(root) != windows.DRIVE_FIXED {
		return errors.New("TUN input requires a fixed local volume")
	}
	current := path[:3]
	for _, part := range strings.Split(path[3:], "\\") {
		if strings.TrimRight(part, " .") != part {
			return errors.New("ambiguous TUN input path")
		}
		current = filepath.Join(current, part)
		name, err := windows.UTF16PtrFromString(current)
		if err != nil {
			return errors.New("invalid TUN input path")
		}
		attr, err := windows.GetFileAttributes(name)
		if err != nil || attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
			(current == path && attr&windows.FILE_ATTRIBUTE_DIRECTORY != 0) {
			return errors.New("TUN input must be a regular file without reparse points")
		}
	}
	return nil
}

func stageTrustedConfig(config *Config) (string, func(), error) {
	if !currentProcessElevated() {
		if config.RequireProtectedConfig {
			return "", nil, errors.New("protected TUN config staging requires an elevated Core")
		}
		// A non-elevated stdio Core cannot create ProgramData's protected
		// directory and does not cross a privilege boundary.
		return config.ConfigPath, func() {}, nil
	}
	if !config.RequireProtectedConfig || config.protected == nil {
		return "", nil, errors.New("elevated Core requires an authorized TUN configuration")
	}
	directory, err := trustedConfigDirectory()
	if err != nil {
		return "", nil, err
	}
	if err := ensureTrustedConfigDirectory(directory); err != nil {
		return "", nil, err
	}
	return stageProtectedConfig(config, directory)
}

// The service supplies the pipe client's SID. For UAC fallback use the
// elevated process token. Never share cached domains between Windows users.
func stageProtectedConfig(config *Config, directory string) (string, func(), error) {
	owner := config.protected.owner
	if owner == "" {
		user, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			return "", nil, fmt.Errorf("identify TUN cache owner: %w", err)
		}
		owner = user.User.Sid.String()
		if owner == "" {
			return "", nil, errors.New("missing TUN cache owner SID")
		}
	}
	cachePath := filepath.Join(directory, "sing-box-"+fileintegrity.SHA256Bytes([]byte(owner))[:32]+".db")
	if err := checkManagedCache(cachePath); err != nil {
		return "", nil, err
	}
	// Keep the source plan immutable across retries. Only the Core can
	// supply a filesystem output, even for the binary's check command.
	doc := maps.Clone(config.protected.document)
	experimental := maps.Clone(doc["experimental"].(configObject))
	cache := maps.Clone(experimental["cache_file"].(configObject))
	cache["path"] = cachePath
	experimental["cache_file"] = cache
	doc["experimental"] = experimental
	data, err := json.Marshal(doc)
	if err != nil {
		return "", nil, fmt.Errorf("encode managed TUN configuration: %w", err)
	}
	// inspectStagedConfig checks this Core-issued digest again before check/run.
	config.ConfigSHA256 = fileintegrity.SHA256Bytes(data)
	return writePinnedConfig(data, directory, config.ConfigSHA256)
}

func checkManagedCache(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open managed TUN cache: %w", err)
	}
	defer windows.CloseHandle(handle)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return fmt.Errorf("inspect managed TUN cache: %w", err)
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || info.NumberOfLinks != 1 {
		return errors.New("managed TUN cache must be a regular file with one link")
	}
	return nil
}

func writePinnedConfig(data []byte, directory string, expectedDigest string) (string, func(), error) {
	temporary, err := os.CreateTemp(directory, "tun-config-*.json")
	if err != nil {
		return "", nil, fmt.Errorf("create protected sing-box config: %w", err)
	}
	path := temporary.Name()
	var removeOnce sync.Once
	remove := func() { removeOnce.Do(func() { _ = os.Remove(path) }) }
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		remove()
		return "", nil, fmt.Errorf("write protected sing-box config: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		remove()
		return "", nil, fmt.Errorf("flush protected sing-box config: %w", err)
	}
	if err := temporary.Close(); err != nil {
		remove()
		return "", nil, fmt.Errorf("close protected sing-box config: %w", err)
	}
	if err := fileintegrity.VerifySHA256(path, expectedDigest); err != nil {
		remove()
		return "", nil, fmt.Errorf("verify protected sing-box config: %w", err)
	}
	return path, remove, nil
}

// PrepareTrustedConfigStorage creates the machine-owned staging boundary used
// by elevated TUN activations. Service installation calls it before exposing
// the named pipe so a standard user cannot pre-position this path.
func PrepareTrustedConfigStorage() error {
	if !currentProcessElevated() {
		return errors.New("preparing trusted TUN config storage requires elevation")
	}
	directory, err := trustedConfigDirectory()
	if err != nil {
		return err
	}
	return ensureTrustedConfigDirectory(directory)
}

func trustedConfigDirectory() (string, error) {
	programData, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return "", fmt.Errorf("resolve ProgramData for trusted TUN config: %w", err)
	}
	return filepath.Join(programData, "HypoMuxCoreRuntime"), nil
}

func currentProcessElevated() bool {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return false
	}
	defer token.Close()
	return token.IsElevated()
}

func ensureTrustedConfigDirectory(path string) error {
	descriptor, err := windows.SecurityDescriptorFromString(trustedConfigDirectorySDDL)
	if err != nil {
		return fmt.Errorf("build protected TUN config ACL: %w", err)
	}
	attributes := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: descriptor,
	}
	if err := createProtectedDirectoryTree(path, &attributes); err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(
		name,
		windows.READ_CONTROL|windows.WRITE_DAC|windows.WRITE_OWNER,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return fmt.Errorf("open protected TUN config directory: %w", err)
	}
	defer windows.CloseHandle(handle)
	var information windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &information); err != nil {
		return fmt.Errorf("inspect protected TUN config directory: %w", err)
	}
	if information.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		information.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return errors.New("protected TUN config directory must not be a reparse point")
	}

	currentDescriptor, err := windows.GetSecurityInfo(
		handle,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION,
	)
	if err != nil {
		return fmt.Errorf("read protected TUN config owner: %w", err)
	}
	currentOwner, _, err := currentDescriptor.Owner()
	if err != nil {
		return fmt.Errorf("decode protected TUN config owner: %w", err)
	}
	administrators, err := windows.StringToSid("S-1-5-32-544")
	if err != nil {
		return fmt.Errorf("resolve Administrators SID: %w", err)
	}
	localSystem, err := windows.StringToSid("S-1-5-18")
	if err != nil {
		return fmt.Errorf("resolve LocalSystem SID: %w", err)
	}
	if currentOwner == nil || (!currentOwner.Equals(administrators) && !currentOwner.Equals(localSystem)) {
		return errors.New("protected TUN config directory has an untrusted owner")
	}

	owner, _, err := descriptor.Owner()
	if err != nil {
		return fmt.Errorf("read protected TUN config target owner: %w", err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return fmt.Errorf("read protected TUN config ACL: %w", err)
	}
	if err := windows.SetSecurityInfo(
		handle,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|
			windows.PROTECTED_DACL_SECURITY_INFORMATION,
		owner,
		nil,
		dacl,
		nil,
	); err != nil {
		return fmt.Errorf("enforce protected TUN config ACL: %w", err)
	}
	return nil
}

func createProtectedDirectoryTree(path string, attributes *windows.SecurityAttributes) error {
	parent := filepath.Dir(path)
	if _, err := os.Stat(parent); errors.Is(err, os.ErrNotExist) {
		if err := createProtectedDirectoryTree(parent, attributes); err != nil {
			return err
		}
	} else if err != nil {
		return fmt.Errorf("inspect protected TUN config parent: %w", err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(name, attributes); err != nil &&
		!errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return fmt.Errorf("create protected TUN config directory: %w", err)
	}
	return nil
}
