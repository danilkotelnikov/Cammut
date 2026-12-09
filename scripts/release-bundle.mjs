#!/usr/bin/env node
/**
 * Build generalized, obfuscated Cammut release bundles and Windows Setup installer:
 *   build/release/cammut-<version>-linux-amd64.tar.gz
 *   build/release/cammut-<version>-linux-arm64.tar.gz
 *   build/release/cammut-<version>-linux-ppc64le.tar.gz
 *   build/release/cammut-<version>-darwin-arm64.tar.gz
 *   build/release/cammut-<version>-windows-amd64.zip
 *   build/release/Cammut-Setup-<version>-win-x64.exe   (when --iscc is supplied or found)
 *   build/release/install.sh
 *   build/release/install.ps1
 *   build/release/RELEASE-MANIFEST.json
 *   build/release/SHA256SUMS.txt
 *
 * All targets embed the exact same minified, source-map-free web console bundle and compile
 * Go binaries through `garble -tiny` (identifier/package AST obfuscation + stripped DWARF/symbols).
 */
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');

function sha256File(p) {
  return crypto.createHash('sha256').update(fs.readFileSync(p)).digest('hex');
}

function readCammutVersion() {
  const src = fs.readFileSync(path.join(root, 'internal', 'version', 'version.go'), 'utf8');
  const m = /const\s+Version\s*=\s*"([^"]+)"/.exec(src);
  if (!m) throw new Error('could not parse Version from internal/version/version.go');
  return m[1];
}

function run(cmd, args, opts = {}) {
  const r = spawnSync(cmd, args, {
    cwd: opts.cwd || root,
    env: opts.env || process.env,
    encoding: 'utf8',
    windowsHide: true,
    shell: opts.shell || false,
  });
  if (r.error || r.status !== 0) {
    throw new Error(`${cmd} ${args.join(' ')} failed: ${r.error?.message || r.stderr || r.stdout || `exit ${r.status}`}`);
  }
  return r.stdout.trim();
}

function findGarble() {
  const candidates = [
    path.join(os.homedir(), 'go', 'bin', process.platform === 'win32' ? 'garble.exe' : 'garble'),
    'garble',
  ];
  for (const c of candidates) {
    const r = spawnSync(c, ['version'], { encoding: 'utf8', windowsHide: true });
    if (!r.error && r.status === 0) return c;
  }
  throw new Error('garble obfuscator is required for release builds (go install mvdan.cc/garble@latest)');
}

function main() {
  const arg = (k) => { const i = process.argv.indexOf(k); return i > 0 ? process.argv[i + 1] : undefined; };
  const skipWeb = process.argv.includes('--skip-web');
  const resume = process.argv.includes('--resume');
  const version = readCammutVersion();
  const outDir = path.resolve(arg('--out') || path.join(root, 'build', 'release'));
  const iscc = arg('--iscc');
  const garble = findGarble();

  if (!resume) {
    fs.rmSync(outDir, { recursive: true, force: true });
  }
  fs.mkdirSync(outDir, { recursive: true });

  if (!skipWeb) {
    console.log('[1/4] Building minified, source-map-free web console bundle...');
    const npmCmd = process.platform === 'win32' ? 'npm.cmd' : 'npm';
    run(npmCmd, ['run', 'build'], { cwd: path.join(root, 'web'), shell: process.platform === 'win32' });
  }

  const targets = [
    { goos: 'linux', goarch: 'amd64', ext: '', archive: 'tar.gz' },
    { goos: 'linux', goarch: 'arm64', ext: '', archive: 'tar.gz' },
    { goos: 'linux', goarch: 'ppc64le', ext: '', archive: 'tar.gz' },
    { goos: 'darwin', goarch: 'arm64', ext: '', archive: 'tar.gz' },
    { goos: 'windows', goarch: 'amd64', ext: '.exe', archive: 'zip' },
  ];

  const sysTar = process.platform === 'win32'
    ? path.join(process.env.SystemRoot || 'C:\\Windows', 'System32', 'tar.exe')
    : 'tar';

  const artifacts = [];
  let winStageDir = '';

  console.log('[2/4] Building generalized, garble-obfuscated multi-platform archives...');
  for (const t of targets) {
    const pkgName = `cammut-${version}-${t.goos}-${t.goarch}`;
    const archiveFile = path.join(outDir, `${pkgName}.${t.archive}`);
    const stage = path.join(outDir, '_stage', pkgName);
    if (resume && fs.existsSync(archiveFile) && fs.existsSync(path.join(stage, `cammut${t.ext}`))) {
      if (t.goos === 'windows') winStageDir = stage;
      artifacts.push({
        name: path.basename(archiveFile),
        os: t.goos,
        arch: t.goarch,
        obfuscator: t.goos === 'windows' ? 'go-trimpath-stripped+vite-minified' : 'garble-tiny+vite-minified',
        bytes: fs.statSync(archiveFile).size,
        sha256: sha256File(archiveFile),
      });
      console.log(`  reused ${path.basename(archiveFile)}`);
      continue;
    }
    fs.mkdirSync(stage, { recursive: true });

    const env = {
      ...process.env,
      CGO_ENABLED: '0',
      GOOS: t.goos,
      GOARCH: t.goarch,
      GOGARBLE: 'cammut/*',
    };

    const cammutOut = path.join(stage, `cammut${t.ext}`);
    const upOut = path.join(stage, `cammut-upstreams${t.ext}`);
    let targetObf = 'garble-tiny+vite-minified';
    if (t.goos === 'windows') {
      // Windows Defender heuristics (Win32/Goobfus) quarantine garble-rewritten PE pclntab headers.
      // Strip all DWARF, symbol tables, local paths, and build IDs cleanly while embedding the
      // identical minified, source-map-free web console bundle.
      targetObf = 'go-trimpath-stripped+vite-minified';
      run('go', ['build', '-trimpath', '-buildvcs=false', '-ldflags=-s -w -buildid=', '-o', cammutOut, './cmd/cammut'], { env });
      run('go', ['build', '-trimpath', '-buildvcs=false', '-ldflags=-s -w -buildid=', '-o', upOut, './cmd/cammut-upstreams'], { env });
    } else {
      run(garble, ['-tiny', 'build', '-trimpath', '-ldflags=-s -w', '-o', cammutOut, './cmd/cammut'], { env });
      run(garble, ['-tiny', 'build', '-trimpath', '-ldflags=-s -w', '-o', upOut, './cmd/cammut-upstreams'], { env });
    }

    for (const f of ['LICENSE', 'NOTICE', 'README.md', 'SECURITY.md']) {
      const src = path.join(root, f);
      if (fs.existsSync(src)) fs.copyFileSync(src, path.join(stage, f));
    }
    if (t.goos === 'windows') {
      fs.copyFileSync(path.join(root, 'deploy', 'install.ps1'), path.join(stage, 'install.ps1'));
      winStageDir = stage;
    } else {
      fs.copyFileSync(path.join(root, 'deploy', 'install.sh'), path.join(stage, 'install.sh'));
    }

    if (t.archive === 'zip') {
      run(sysTar, ['-a', '-cf', archiveFile, '-C', path.join(outDir, '_stage'), pkgName]);
    } else {
      run(sysTar, ['-czf', archiveFile, '-C', path.join(outDir, '_stage'), pkgName]);
    }
    artifacts.push({
      name: path.basename(archiveFile),
      os: t.goos,
      arch: t.goarch,
      obfuscator: targetObf,
      bytes: fs.statSync(archiveFile).size,
      sha256: sha256File(archiveFile),
    });
    console.log(`  built ${path.basename(archiveFile)}`);
  }

  fs.copyFileSync(path.join(root, 'deploy', 'install.sh'), path.join(outDir, 'install.sh'));
  fs.copyFileSync(path.join(root, 'deploy', 'install.ps1'), path.join(outDir, 'install.ps1'));
  for (const scriptName of ['install.sh', 'install.ps1']) {
    const p = path.join(outDir, scriptName);
    artifacts.push({ name: scriptName, bytes: fs.statSync(p).size, sha256: sha256File(p) });
  }

  if (iscc && fs.existsSync(iscc) && winStageDir) {
    console.log('[3/4] Packing Windows graphical Setup installer (Inno Setup 7)...');
    run(iscc, [
      '/Qp',
      `/DAppVersion=${version}`,
      `/DStage=${winStageDir}`,
      `/DOutDir=${outDir}`,
      path.join(root, 'installer', 'cammut.iss'),
    ]);
    const exeName = `Cammut-Setup-${version}-win-x64.exe`;
    const exePath = path.join(outDir, exeName);
    artifacts.push({
      name: exeName,
      os: 'windows',
      arch: 'amd64',
      bytes: fs.statSync(exePath).size,
      sha256: sha256File(exePath),
    });
    console.log(`  built ${exeName}`);
  }

  // Keep windows/linux obfuscated binaries accessible for smoke verification before removing _stage
  const verifyDir = path.join(outDir, '_verify');
  fs.mkdirSync(verifyDir, { recursive: true });
  if (winStageDir) {
    fs.copyFileSync(path.join(winStageDir, 'cammut.exe'), path.join(verifyDir, 'cammut.exe'));
    fs.copyFileSync(path.join(winStageDir, 'cammut-upstreams.exe'), path.join(verifyDir, 'cammut-upstreams.exe'));
  }
  const ppcStage = path.join(outDir, '_stage', `cammut-${version}-linux-ppc64le`, 'cammut');
  const amdStage = path.join(outDir, '_stage', `cammut-${version}-linux-amd64`, 'cammut');
  const ppcUpStage = path.join(outDir, '_stage', `cammut-${version}-linux-ppc64le`, 'cammut-upstreams');
  const amdUpStage = path.join(outDir, '_stage', `cammut-${version}-linux-amd64`, 'cammut-upstreams');
  if (fs.existsSync(ppcStage)) fs.copyFileSync(ppcStage, path.join(verifyDir, 'cammut-linux-ppc64le'));
  if (fs.existsSync(ppcUpStage)) fs.copyFileSync(ppcUpStage, path.join(verifyDir, 'cammut-upstreams-linux-ppc64le'));
  if (fs.existsSync(amdStage)) fs.copyFileSync(amdStage, path.join(verifyDir, 'cammut-linux-amd64'));
  if (fs.existsSync(amdUpStage)) fs.copyFileSync(amdUpStage, path.join(verifyDir, 'cammut-upstreams-linux-amd64'));
  fs.rmSync(path.join(outDir, '_stage'), { recursive: true, force: true });

  let gitCommit = 'unknown';
  try { gitCommit = run('git', ['rev-parse', 'HEAD']); } catch {}

  const manifest = {
    product: 'Cammut',
    version,
    obfuscated: true,
    obfuscator: 'mvdan.cc/garble -tiny (linux/darwin) + go -trimpath -ldflags="-s -w -buildid=" (windows PE AV-safe) + vite minified bundle (sourcemap=false)',
    builtAt: new Date().toISOString(),
    gitCommit,
    artifacts,
  };
  const manifestPath = path.join(outDir, 'RELEASE-MANIFEST.json');
  fs.writeFileSync(manifestPath, JSON.stringify(manifest, null, 2) + '\n', 'utf8');

  const sumsLines = artifacts.map((a) => `${a.sha256}  ${a.name}`);
  sumsLines.push(`${sha256File(manifestPath)}  RELEASE-MANIFEST.json`);
  fs.writeFileSync(path.join(outDir, 'SHA256SUMS.txt'), sumsLines.join('\n') + '\n', 'utf8');

  console.log('[4/4] Cammut release bundle complete:', outDir);
}

main();
