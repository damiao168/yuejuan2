//! WIA 只发现系统驱动清单；设备可见不代表已经验证直接采集能力。

use super::ScannerDevice;
#[cfg(windows)]
use serde::Deserialize;
#[cfg(windows)]
use sha2::{Digest, Sha256};

#[cfg(windows)]
mod powershell;

#[cfg(windows)]
// 设备和配置数据不会拼入脚本。
const INVENTORY_SCRIPT: &str = r#"
$m = New-Object -ComObject WIA.DeviceManager
@($m.DeviceInfos | Where-Object {$_.Type -eq 1} | ForEach-Object {[PSCustomObject]@{name=$_.Properties['Name'].Value; id=$_.DeviceID; status='ready'}}) | ConvertTo-Json -Compress
"#;

pub(super) fn inventory_devices() -> Result<Vec<ScannerDevice>, String> {
    #[cfg(windows)]
    {
        run_inventory(INVENTORY_SCRIPT)
    }
    #[cfg(not(windows))]
    {
        Err("scanner WIA inventory is only available on Windows".into())
    }
}

#[cfg(windows)]
fn run_inventory(script: &str) -> Result<Vec<ScannerDevice>, String> {
    let output = powershell::run(script)
        .map_err(|error| format!("cannot run Windows WIA inventory: {error}"))?;
    if !output.status.success() {
        let stderr = String::from_utf8_lossy(&output.stderr);
        return Err(if stderr.trim().is_empty() {
            format!("Windows WIA inventory failed: {}", output.status)
        } else {
            stderr.trim().to_string()
        });
    }
    let json = std::str::from_utf8(&output.stdout)
        .map_err(|_| "Windows WIA inventory returned invalid UTF-8 device data")?;
    parse_windows_inventory(json)
}

#[cfg(windows)]
#[derive(Deserialize)]
struct WindowsInventoryEntry {
    #[serde(default)]
    name: String,
    #[serde(default)]
    id: String,
    #[serde(default)]
    status: String,
}

#[cfg(windows)]
fn parse_windows_inventory(json: &str) -> Result<Vec<ScannerDevice>, String> {
    if json.trim().is_empty() || json.trim() == "null" {
        return Ok(Vec::new());
    }
    let entries: Vec<WindowsInventoryEntry> = match serde_json::from_str(json) {
        // PowerShell 在单台设备时可能输出对象，多台时输出数组；两种形式都要接受。
        Ok(items) => items,
        Err(_) => vec![serde_json::from_str(json)
            .map_err(|_| "Windows WIA inventory returned invalid device data")?],
    };
    Ok(entries
        .into_iter()
        .filter(|entry| !entry.id.trim().is_empty())
        .map(|entry| ScannerDevice {
            fingerprint: fingerprint(&entry.id),
            display_name: if entry.name.trim().is_empty() {
                "Unnamed WIA scanner".into()
            } else {
                entry.name
            },
            driver_status: if entry.status.trim().is_empty() {
                "unknown".into()
            } else {
                entry.status
            },
            bridge: "wia_inventory".into(),
        })
        .collect())
}

#[cfg(windows)]
fn fingerprint(value: &str) -> String {
    let mut digest = Sha256::new();
    digest.update(value.as_bytes());
    let hex = digest
        .finalize()
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect::<String>();
    format!("wia:{}", &hex[..24])
}

#[cfg(all(test, windows))]
mod tests {
    use super::*;
    use std::time::{Duration, Instant};

    #[test]
    fn inventory_preserves_unicode_device_name() {
        let devices = run_inventory(
            "[PSCustomObject]@{name='高速扫描仪'; id='wia-test'; status='ready'} | ConvertTo-Json -Compress",
        )
        .expect("parse inventory from Windows PowerShell");
        assert_eq!(devices.len(), 1);
        assert_eq!(devices[0].display_name, "高速扫描仪");
    }

    #[test]
    fn inventory_returns_timeout_within_five_seconds() {
        let started = Instant::now();
        let error = run_inventory("[System.Threading.Thread]::Sleep(30000)")
            .expect_err("inventory should time out");
        let elapsed = started.elapsed();

        assert_eq!(
            error,
            "cannot run Windows WIA inventory: inventory process timed out"
        );
        assert!(
            elapsed < Duration::from_secs(5),
            "inventory took {elapsed:?}"
        );
    }
}
