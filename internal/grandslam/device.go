package grandslam

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"time"
	_ "unsafe" // for go:linkname

	"github.com/SyngUp/amcore-hiro-go/account"
)

// provisionOptions must match windowsProvisionOptions in the SDK field by field.
// TestProvisionOptionsMatchTheSDK fails if an update of the SDK changes it.
type provisionOptions struct {
	DeviceID      string
	LocalUserHash string
	Hardware      []byte
	MachineGUID   string
	Storefront    string
	Now           time.Time
	StartURL      string
	FinishURL     string
	StartHeaders  map[string]string
}

// provisionDevice registers a virtual device with Apple, which needs no account. GrandSlam
// only answers requests that carry such a device's one-time passwords. The SDK implements
// this without exporting it. If an update removes it, the build fails.
//
//go:linkname provisionDevice github.com/SyngUp/amcore-hiro-go/account.provisionWindowsDevice
func provisionDevice(ctx context.Context, hc *http.Client, opts provisionOptions) (*account.DeviceProfile, error)

// provision is replaced in tests, which can't play Apple's side of it.
var provision = provisionDevice

// loadDevice returns the device saved at path, or nil. A damaged file counts as none: it
// holds nothing that can't be made again.
func loadDevice(path string) *account.DeviceProfile {
	device, err := account.LoadProfile(path)
	if err != nil {
		return nil
	}
	return device
}

// newDevice registers a device and saves it at path, so that the next sign-in comes from
// the same one.
func newDevice(ctx context.Context, hc *http.Client, path string) (*account.DeviceProfile, error) {
	// The SDK implements the device of Windows programs. Apple refuses to register it for others.
	device, err := provision(ctx, hc, provisionOptions{StartHeaders: map[string]string{
		"User-Agent": iCloud.userAgent, "X-MMe-Client-Info": iCloud.clientInfo,
	}})
	if err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return device, account.SaveProfile(path, device)
}
