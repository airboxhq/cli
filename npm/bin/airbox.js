#!/usr/bin/env node
// Runs the Airbox CLI from npm: downloads the binary for this platform from the GitHub release of this package's
// version once, checks it against the release's checksums.txt, keeps it in the user's cache and passes everything on.
'use strict';

const { spawnSync } = require('node:child_process');
const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { version } = require('../package.json');

const RELEASES = process.env.AIRBOX_CLI_RELEASES || 'https://github.com/airboxhq/cli/releases/download';
const SYSTEMS = { darwin: 'darwin', linux: 'linux', win32: 'windows' };
const ARCHES = { x64: 'amd64', arm64: 'arm64' };

function binaryName() {
    const system = SYSTEMS[process.platform];
    const arch = ARCHES[process.arch];

    if (!system || !arch) {
        throw new Error(
            `there is no build for ${process.platform} ${process.arch}. See https://github.com/airboxhq/cli/releases`,
        );
    }

    return `airbox_${system}_${arch}${system === 'windows' ? '.exe' : ''}`;
}

function cacheDir() {
    const base =
        process.env.AIRBOX_CLI_CACHE ||
        (process.platform === 'win32'
            ? process.env.LOCALAPPDATA || os.tmpdir()
            : process.env.XDG_CACHE_HOME || path.join(os.homedir(), '.cache'));

    return path.join(base, 'airbox', version);
}

async function download(url) {
    const response = await fetch(url);

    if (!response.ok) {
        throw new Error(`${url} answered ${response.status}`);
    }

    return Buffer.from(await response.arrayBuffer());
}

async function install(target, name) {
    const release = `${RELEASES}/v${version}`;
    const [binary, sums] = await Promise.all([download(`${release}/${name}`), download(`${release}/checksums.txt`)]);
    const line = sums
        .toString()
        .split('\n')
        .map((entry) => entry.trim().split(/\s+/))
        .find(([, file]) => file === name);
    const actual = crypto.createHash('sha256').update(binary).digest('hex');

    if (!line || line[0] !== actual) {
        throw new Error(`the download of ${name} does not match the release's checksums.txt`);
    }

    fs.mkdirSync(path.dirname(target), { recursive: true });
    const partial = `${target}.${process.pid}`;
    fs.writeFileSync(partial, binary, { mode: 0o755 });
    fs.renameSync(partial, target);
}

async function main() {
    const name = binaryName();
    const target = path.join(cacheDir(), name);

    if (!fs.existsSync(target)) {
        process.stderr.write(`Downloading the Airbox CLI ${version}…\n`);
        await install(target, name);
    }

    const result = spawnSync(target, process.argv.slice(2), { stdio: 'inherit' });

    if (result.error) {
        throw result.error;
    }

    process.exitCode = result.status ?? 1;
}

main().catch((error) => {
    process.stderr.write(`airbox: ${error.message}\n`);
    process.exitCode = 1;
});
