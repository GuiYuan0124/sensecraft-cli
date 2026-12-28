# sensecraft-cli — firmware commands

Binary: `sensecraft-cli`. These helpers prepare Hub `flash-firmware` blocks. They do **not** flash devices (flashing stays L3 / Console).

Auth: `firmware advise` is offline (no Access Key). `firmware import-release --upload` needs an active SenseCAP Access Key for type-4 upload.

## `firmware advise`

**Status: implemented.** Look up `flash-firmware.device_defaults` and print which firmware shape to upload for a board’s default `flash_address`.

| Flag | Required | Notes |
|------|----------|-------|
| `--list` | one of | Print the full device table |
| `--device-id` | one of | Hub material SKU |
| `--name` | one of | Friendly name match (e.g. `sticky`) |

```bash
sensecraft-cli firmware advise --list
sensecraft-cli firmware advise --device-id 100056818
sensecraft-cli firmware advise --name sticky
```

Same guidance appears on `app blocks` → `flash-firmware.device_defaults` and in [tool-blocks.md](tool-blocks.md).

## `firmware import-release`

**Status: implemented.** Import an ESP firmware-release directory (`firmware.bin` + `manifest.json`) into a Hub `flash-firmware` block JSON.

| Flag | Required | Notes |
|------|----------|-------|
| `--path` | yes | Release directory |
| `--device-id` | yes | Hub SKU for address / policy checks |
| `--upload` | no | Upload `firmware.bin` as type 4 and fill `firmware_url` |
| `--checksum` | no | Include local checksum in output |
| `--name` | no | Optional OSS `file_name` for `--upload` (same flag as `file upload --name`) |
| `--dry-run` | no | Never upload; print block without `firmware_url` |

CLI verifies `image.size` / `image.sha256`, rejects truncated/replaced BIN, checks `layout.base_address` against the SKU, and prints a block with `flash_mode=bin`, `flash_baud_rate`, `precheck_fields`, and `post_flash_config` from the release manifest. If `firmware.bin` contains an official Device API path (`/deviceapi/ai-services/v1/chat/completions`, `.../audio/transcriptions`, `.../audio/speech`, `.../images/generations`) and `precheck_fields` is missing any of `api_origin`, `device_eui`, `device_key`, `org_id`, import fails and names the missing keys. If the four keys are present, import writes Hub `sensecraft_capabilities` from those Device API paths (`LLM`, `ASR`, `TTS`, `Image generation`). Hardware `app-config.json` must not carry `sensecraft_capabilities`. Official credential fields and `wifi_ssid` / `wifi_password` are imported as optional. Put `block` into `deployment.blocks` for `app create` / `app update`.

```bash
sensecraft-cli firmware import-release --path .codecraft/release --device-id 100056818
sensecraft-cli firmware import-release --path .codecraft/release --device-id 100056818 --upload --checksum
```

After import, run `app precheck --manifest …` before upload/publish when secrets or `precheck_fields` are involved. Details: [tool-blocks.md](tool-blocks.md).
