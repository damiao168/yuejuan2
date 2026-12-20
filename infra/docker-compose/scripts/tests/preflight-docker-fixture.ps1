function New-PreflightDockerFixture([string]$Directory) {
    New-Item -ItemType Directory -Path $Directory -Force | Out-Null
    # Python 在 Windows 通过 CreateProcess 启动 docker.exe，父 PowerShell 的函数和 .cmd 文件不能当作替代。
    if ($env:OS -eq 'Windows_NT') {
        $compiler = Join-Path $env:WINDIR 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
        $source = Join-Path $Directory 'DockerFixture.cs'
        $executable = Join-Path $Directory 'docker.exe'
        @'
using System;
using System.IO;

class DockerFixture {
    static int Main(string[] args) {
        string command = String.Join(" ", args);
        File.AppendAllText(Environment.GetEnvironmentVariable("EDUGRADE_TEST_DOCKER_LOG"), command + Environment.NewLine);
        string failure = Environment.GetEnvironmentVariable("EDUGRADE_TEST_DOCKER_FAILURE");
        if (command.StartsWith("version ") && failure == "version") return 1;
        if (command.StartsWith("version ")) Console.WriteLine("Docker server fixture");
        if (command == "compose version") Console.WriteLine("Docker Compose fixture");
        bool render = command.EndsWith(" config --format json");
        if ((render || command.EndsWith(" config --quiet")) && failure == "config") {
            Console.WriteLine("synthetic-credential-that-must-not-appear");
            Console.Error.WriteLine("synthetic-credential-that-must-not-appear");
            return 1;
        }
        if (render) Console.WriteLine("{\"services\":{\"api-gateway\":{\"cpus\":2,\"mem_limit\":\"1073741824\"}}}");
        return command == ("image inspect -- " + Environment.GetEnvironmentVariable("EDUGRADE_TEST_DOCKER_MISSING_IMAGE")) ? 1 : 0;
    }
}
'@ | Set-Content -LiteralPath $source -Encoding ascii
        & $compiler /nologo /target:exe "/out:$executable" $source
        if ($LASTEXITCODE -ne 0) { throw 'Could not build the isolated Docker command fixture.' }
    } else {
        $executable = Join-Path $Directory 'docker'
        $shellFixture = @'
#!/bin/sh
printf '%s\n' "$*" >> "$EDUGRADE_TEST_DOCKER_LOG"
case "$*" in
    version\ *)
        if [ "$EDUGRADE_TEST_DOCKER_FAILURE" = version ]; then exit 1; fi
        printf '%s\n' 'Docker server fixture';;
    'compose version') printf '%s\n' 'Docker Compose fixture';;
    *' config --quiet'|*' config --format json')
        if [ "$EDUGRADE_TEST_DOCKER_FAILURE" = config ]; then
            printf '%s\n' 'synthetic-credential-that-must-not-appear'
            printf '%s\n' 'synthetic-credential-that-must-not-appear' >&2
            exit 1
        fi
        case "$*" in
            *' config --format json') printf '%s\n' '{"services":{"api-gateway":{"cpus":2,"mem_limit":"1073741824"}}}' ;;
        esac;;
    "image inspect -- $EDUGRADE_TEST_DOCKER_MISSING_IMAGE") exit 1;;
esac
exit 0
'@
        # 仓库的 .ps1 使用 CRLF，Linux 直接执行时 shebang 必须是 LF。
        [IO.File]::WriteAllText($executable, $shellFixture.Replace([string][char]13, '') + [char]10, [Text.Encoding]::ASCII)
        & chmod +x $executable
        if ($LASTEXITCODE -ne 0) { throw 'Could not prepare the isolated Docker command fixture.' }
    }
}
