"""Build a release binary for Windows or Linux with a version and UTC build time."""
import argparse
from datetime import datetime, timezone
import os
from pathlib import Path
import re
import subprocess
import sys


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--version', help='release version (default: YYYY.MM.DD.HHMM UTC)')
    parser.add_argument('--os', choices=['windows', 'linux'], default='windows' if os.name == 'nt' else 'linux')
    parser.add_argument('--arch', choices=['amd64','arm64'], default='amd64')
    parser.add_argument('--output')
    parser.add_argument('--build-time', help='UTC, YYYY-MM-DDTHH:MM:SSZ (default: now)')
    parser.add_argument('--debug-symbols', action='store_true', help='retain Go symbols and DWARF for debugger builds')
    args = parser.parse_args()
    stamp = datetime.strptime(args.build_time,'%Y-%m-%dT%H:%M:%SZ').replace(tzinfo=timezone.utc) if args.build_time else datetime.now(timezone.utc).replace(microsecond=0)
    output = args.output or ('stratumproxy.exe' if args.os == 'windows' else 'stratumproxy')
    version = args.version if args.version is not None else stamp.strftime('%Y.%m.%d.%H%M')
    if not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9._+-]{0,63}', version):
        parser.error('invalid version')
    when = stamp.strftime('%Y-%m-%dT%H:%M:%SZ')
    root = Path(__file__).resolve().parents[1]
    ldflags = [] if args.debug_symbols else ['-s', '-w']
    ldflags.extend(['-X', f'stratumproxy/config.GitTag={version}', '-X', f'stratumproxy/config.BuildTime={when}'])
    subprocess.run(['go', 'build', '-buildvcs=false', '-trimpath', '-tags', 'self_cfg,publish_log', '-ldflags', ' '.join(ldflags),
                    '-o', output, '.'], cwd=root, check=True,
                   env={**os.environ, 'CGO_ENABLED':'0', 'GOOS':args.os, 'GOARCH':args.arch})
    print(f'{version} | {when} | {args.os}/{args.arch} | {output}')


if __name__ == '__main__':
    main()
