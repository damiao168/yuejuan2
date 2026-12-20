//! WIA 清单的过渡进程桥接。枚举超时后请求 Windows 终止 PowerShell。

use std::ffi::{c_void, OsString};
use std::io::{self, Read};
use std::os::windows::ffi::OsStringExt;
use std::os::windows::io::{AsRawHandle, RawHandle};
use std::os::windows::process::CommandExt;
use std::path::PathBuf;
use std::process::{Child, Command, Output, Stdio};
use std::ptr::null_mut;
use std::thread;
use std::time::{Duration, Instant};

const CREATE_NO_WINDOW: u32 = 0x0800_0000;
const ERROR_BROKEN_PIPE: i32 = 109;
// 枚举须在五秒内返回。提前 250 毫秒请求终止，为线程调度和关闭进程句柄留出余量。
const INVENTORY_TIMEOUT: Duration = Duration::from_millis(4_750);
const POLL_INTERVAL: Duration = Duration::from_millis(10);
// 每条流最多缓存 1 MiB。驱动持续输出时及时报错，以免占满桌面进程内存。
const MAX_STREAM_BYTES: usize = 1024 * 1024;

// COM 枚举失败时以错误退出，避免误报无设备。固定模块目录和 UTF-8 输出，避免继承用户模块路径及系统代码页。
const SCRIPT_HEADER: &str = r#"
$ErrorActionPreference = 'Stop'
$env:PSModulePath = [System.IO.Path]::Combine($PSHOME, 'Modules')
[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
"#;

#[link(name = "kernel32")]
extern "system" {
    fn GetSystemDirectoryW(buffer: *mut u16, capacity: u32) -> u32;
    fn PeekNamedPipe(
        pipe: RawHandle,
        buffer: *mut c_void,
        buffer_size: u32,
        bytes_read: *mut u32,
        bytes_available: *mut u32,
        bytes_left: *mut u32,
    ) -> i32;
}

pub(super) fn run(script: &str) -> io::Result<Output> {
    let deadline = Instant::now() + INVENTORY_TIMEOUT;
    capture_child(&mut spawn(script)?, deadline)
}

fn spawn(script: &str) -> io::Result<Child> {
    // 系统目录由 Win32 查询，避免受 SystemRoot 或 PATH 环境变量影响。
    let powershell_dir = system_directory()?.join(r"WindowsPowerShell\v1.0");
    Command::new(powershell_dir.join("powershell.exe"))
        .current_dir(&powershell_dir)
        .args(["-NoProfile", "-NonInteractive", "-Command"])
        .arg(format!("{SCRIPT_HEADER}{script}"))
        .creation_flags(CREATE_NO_WINDOW)
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
}

fn system_directory() -> io::Result<PathBuf> {
    let mut buffer = vec![0u16; 260];
    loop {
        // SAFETY: 缓冲区可写，长度按 UTF-16 单元传入，调用结束后指针不再使用。
        let size =
            unsafe { GetSystemDirectoryW(buffer.as_mut_ptr(), buffer.len() as u32) } as usize;
        if size == 0 {
            return Err(io::Error::last_os_error());
        }
        if size >= buffer.len() {
            buffer.resize(size + 1, 0);
            continue;
        }

        let path = PathBuf::from(OsString::from_wide(&buffer[..size]));
        return if path.is_absolute() {
            Ok(path)
        } else {
            Err(io::Error::other("Windows system directory is not absolute"))
        };
    }
}

fn capture_child(child: &mut Child, deadline: Instant) -> io::Result<Output> {
    let result = collect_output(child, deadline);
    if let Err(error) = &result {
        // Windows 强制终止由系统异步完成。这里关闭句柄时不等待仍在取消的驱动 I/O。
        if let Err(kill_error) = child.kill() {
            return Err(io::Error::new(
                error.kind(),
                format!("{error}; cannot stop inventory process: {kill_error}"),
            ));
        }
    }
    result
}

fn collect_output(child: &mut Child, deadline: Instant) -> io::Result<Output> {
    let mut stdout = child.stdout.take().expect("stdout was piped");
    let mut stderr = child.stderr.take().expect("stderr was piped");
    let mut stdout_data = Vec::new();
    let mut stderr_data = Vec::new();

    loop {
        if Instant::now() >= deadline {
            return Err(io::Error::new(
                io::ErrorKind::TimedOut,
                "inventory process timed out",
            ));
        }
        let status = child.try_wait()?;
        let stdout_ready = read_ready(&mut stdout, &mut stdout_data)?;
        let stderr_ready = read_ready(&mut stderr, &mut stderr_data)?;
        if !stdout_ready && !stderr_ready {
            // 子进程退出后取完已有数据即可；继承的写句柄可能使 EOF 一直不出现。
            if let Some(status) = status {
                return Ok(Output {
                    status,
                    stdout: stdout_data,
                    stderr: stderr_data,
                });
            }
            thread::sleep(POLL_INTERVAL.min(deadline.saturating_duration_since(Instant::now())));
        }
    }
}

fn read_ready(pipe: &mut (impl AsRawHandle + Read), output: &mut Vec<u8>) -> io::Result<bool> {
    let mut available = 0;
    // SAFETY: 管道句柄归调用方所有，available 可写，其余输出参数由 API 允许省略。
    let success = unsafe {
        PeekNamedPipe(
            pipe.as_raw_handle(),
            null_mut(),
            0,
            null_mut(),
            &mut available,
            null_mut(),
        )
    };
    if success == 0 {
        let error = io::Error::last_os_error();
        return if error.raw_os_error() == Some(ERROR_BROKEN_PIPE) {
            Ok(false)
        } else {
            Err(error)
        };
    }
    if available == 0 {
        return Ok(false);
    }
    if available as usize > MAX_STREAM_BYTES - output.len() {
        return Err(io::Error::other(
            "inventory process exceeded its output limit",
        ));
    }

    // 每条流只有这个读取者。每轮读取已缓冲的一小块，防止一条流独占处理时间。
    let mut buffer = [0u8; 8192];
    let length = buffer.len().min(available as usize);
    let read = pipe.read(&mut buffer[..length])?;
    output.extend_from_slice(&buffer[..read]);
    Ok(read != 0)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn capture_drains_both_full_pipes_and_keeps_exit_status() {
        let output = run(
            "[Console]::Out.Write('o' * 200000); [Console]::Error.Write('e' * 200000); exit 17",
        )
        .expect("capture Windows PowerShell output");
        assert_eq!(output.status.code(), Some(17));
        assert_eq!(output.stdout, vec![b'o'; 200_000]);
        assert_eq!(output.stderr, vec![b'e'; 200_000]);
    }

    #[test]
    fn timed_out_inventory_requests_termination_and_returns_without_waiting() {
        let mut child =
            spawn("[System.Threading.Thread]::Sleep(30000)").expect("start sleeping child");
        let started = Instant::now();
        let timeout = Duration::from_millis(250);
        let error = capture_child(&mut child, started + timeout).expect_err("timeout expected");
        assert_eq!(error.kind(), io::ErrorKind::TimedOut);
        assert!(started.elapsed() >= timeout);
        assert!(started.elapsed() < INVENTORY_TIMEOUT);

        // 在测试中单独轮询退出状态，验证运行器确实请求终止子进程。
        let cleanup_deadline = Instant::now() + INVENTORY_TIMEOUT;
        loop {
            if let Some(status) = child.try_wait().expect("check child exit") {
                assert!(!status.success());
                break;
            }
            assert!(Instant::now() < cleanup_deadline, "child still running");
            thread::sleep(POLL_INTERVAL);
        }
    }
}
