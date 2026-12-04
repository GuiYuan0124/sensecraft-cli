package firmware

import (
	"encoding/json"
	"fmt"
	"strings"

	cmdctx "sensecraft-cloud-terminal/internal/app"
	"sensecraft-cloud-terminal/internal/service"

	"github.com/spf13/cobra"
)

// NewFirmwareCmd returns firmware helper commands for Agents (no OSS write).
func NewFirmwareCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "firmware",
		Short: "Firmware upload advice for SenseCraft flash-firmware boards",
	}
	cmd.AddCommand(newFirmwareAdviseCmd())
	cmd.AddCommand(newFirmwareImportReleaseCmd())
	return cmd
}

func newFirmwareAdviseCmd() *cobra.Command {
	var deviceID, name string
	var list bool
	cmd := &cobra.Command{
		Use:   "advise",
		Short: "Print which firmware to upload for a board's default flash_address (JSON)",
		Long: `Look up flash-firmware.device_defaults and print upload guidance.

The CLI does not compile firmware. It tells Agents, for each supported device's
default flash_address, what shape of binary to upload (merged vs app-region vs
muse-gadget.bin), what not to upload, and which config flags to set.

Offline — no auth or network.

Examples:
  sensecraft-cli firmware advise --list
  sensecraft-cli firmware advise --device-id 100056818
  sensecraft-cli firmware advise --name sticky`,
		RunE: func(cmd *cobra.Command, args []string) error {
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			if list {
				return enc.Encode(map[string]any{
					"rule": "Match device default flash_address → upload that firmware shape. CLI does not generate binaries.",
					"address_to_upload": map[string]string{
						"0x0":     "merged firmware (bootloader+partitions+app), except Grove .bin/.hex and ordinary XIAO dual-path",
						"0x90000": "application-region .bin only (E100x / e-paper)",
						"0x4000":  "application-region .bin only (Wio)",
						"0x10000": "ordinary XIAO application package only",
						"muse":    "muse-gadget.bin only; keep device default flash_address in config (never write 0x20000)",
					},
					"devices": service.FirmwareAdviseList(),
				})
			}
			res, err := service.FirmwareAdvise(strings.TrimSpace(deviceID), strings.TrimSpace(name))
			if err != nil {
				return err
			}
			return enc.Encode(res)
		},
	}
	cmd.Flags().StringVar(&deviceID, "device-id", "", "Material SKU (preferred; example Sticky 100056818)")
	cmd.Flags().StringVar(&name, "name", "", "Board name substring when SKU is unknown (e.g. sticky, watcher, e1001, epaper)")
	cmd.Flags().BoolVar(&list, "list", false, "List every supported board: default address → what to upload")
	return cmd
}

func newFirmwareImportReleaseCmd() *cobra.Command {
	var path, deviceID, fileName string
	var upload, checksum, dryRun bool
	cmd := &cobra.Command{
		Use:   "import-release",
		Short: "Import a codecraft firmware-release dir into a Hub flash-firmware block (JSON)",
		Long: `Load an ESP firmware-release directory (exactly firmware.bin + manifest.json),
verify image size/sha256, check layout.base_address against the Hub SKU, and print a
deployment block ready for app create/update.

With --upload, uploads firmware.bin via type-4 and fills firmware_url. Without
--upload (or with --dry-run), prints the block without a URL for local inspection.

Examples:
  sensecraft-cli firmware import-release --path .codecraft/release --device-id 100056818
  sensecraft-cli firmware import-release --path .codecraft/release --device-id 100056818 --upload --checksum`,
		RunE: func(cmd *cobra.Command, args []string) error {
			rel, err := service.LoadEspFirmwareRelease(strings.TrimSpace(path))
			if err != nil {
				return err
			}
			addr, err := service.AssertReleaseAddressMatchesSKU(rel, strings.TrimSpace(deviceID), nil)
			if err != nil {
				return err
			}
			firmwareURL := ""
			firmwareName := strings.TrimSpace(fileName)
			if firmwareName == "" {
				firmwareName = "firmware.bin"
			}
			size := rel.BinSize
			if upload && !dryRun {
				ctx, err := cmdctx.GetAICmdContext()
				if err != nil {
					return err
				}
				fs := service.GetFileService(ctx)
				up, err := fs.UploadFile(service.FileUploadParams{
					Path:     rel.BinPath,
					FileType: service.FileTypeFirmware,
					Checksum: checksum,
					Name:     firmwareName,
					DeviceID: strings.TrimSpace(deviceID),
				})
				if err != nil {
					return err
				}
				firmwareURL = up.FileURL
				firmwareName = up.FileName
				size = up.Size
			}
			block, err := service.BuildFlashFirmwareBlockFromRelease(
				rel, strings.TrimSpace(deviceID), addr, firmwareURL, firmwareName, size,
			)
			if err != nil {
				return err
			}
			if firmwareURL != "" {
				body := map[string]any{"deployment": map[string]any{"blocks": []any{block}}}
				if err := service.ValidateDeploymentBlocks(body); err != nil {
					return fmt.Errorf("built block failed validation: %w", err)
				}
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(map[string]any{
				"release_dir":     rel.Dir,
				"target":          rel.Manifest.Target,
				"device_id":       strings.TrimSpace(deviceID),
				"flash_address":   addr,
				"firmware_sha256": rel.BinSHA,
				"uploaded":        firmwareURL != "",
				"block":           block,
				"note":            "Put block into deployment.blocks for app create/update. Secrets stay empty until device config.",
			})
		},
	}
	cmd.Flags().StringVar(&path, "path", "", "Path to firmware-release directory (firmware.bin + manifest.json)")
	cmd.Flags().StringVar(&deviceID, "device-id", "", "Hub material SKU (required; must match release base_address)")
	cmd.Flags().StringVar(&fileName, "name", "", "Optional OSS file_name for --upload")
	cmd.Flags().BoolVar(&upload, "upload", false, "Upload firmware.bin as type 4 and fill firmware_url")
	cmd.Flags().BoolVar(&checksum, "checksum", false, "Compute MD5 on upload (with --upload)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Never upload; print block without firmware_url")
	_ = cmd.MarkFlagRequired("path")
	_ = cmd.MarkFlagRequired("device-id")
	return cmd
}
