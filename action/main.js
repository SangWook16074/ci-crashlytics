// Starts the ci-crashlytics collector as a detached background process.
// Fail-open: any problem is reported as a warning and never fails the job.
'use strict';
const { spawn, spawnSync } = require('child_process');
const fs = require('fs');
const path = require('path');
const os = require('os');

const input = (n, d) => (process.env[`INPUT_${n.replace(/ /g, '_').toUpperCase()}`] || d || '').trim();
const appendFile = (envName, line) => { const f = process.env[envName]; if (f) fs.appendFileSync(f, line + os.EOL); };
const warn = (m) => console.log(`::warning title=ci-crashlytics::${m}`);

function main() {
  if (process.platform !== 'linux') return warn(`unsupported platform ${process.platform}; diagnostics disabled`);
  const arch = { x64: 'amd64', arm64: 'arm64' }[process.arch];
  if (!arch) return warn(`unsupported arch ${process.arch}; diagnostics disabled`);
  const bin = path.join(__dirname, '..', 'bin', `ci-crashlytics-linux-${arch}`);
  if (!fs.existsSync(bin)) return warn(`binary not found: ${bin}`);
  fs.chmodSync(bin, 0o755);

  const dir = path.join(process.env.RUNNER_TEMP || os.tmpdir(), 'ci-crashlytics');
  fs.mkdirSync(dir, { recursive: true });
  // `ci-crashlytics` on PATH for the optional `ci-crashlytics run -- <cmd>` wrapper.
  const binDir = path.join(dir, 'bin');
  fs.mkdirSync(binDir, { recursive: true });
  const link = path.join(binDir, 'ci-crashlytics');
  try { fs.unlinkSync(link); } catch (_) {}
  fs.symlinkSync(bin, link);
  appendFile('GITHUB_PATH', binDir);
  appendFile('GITHUB_ENV', `CI_CRASHLYTICS_DIR=${dir}`);
  appendFile('GITHUB_OUTPUT', `dir=${dir}`);

  const args = ['collect', '--dir', dir,
    '--interval', `${input('interval', '2')}s`,
    '--warning-threshold', input('warning-threshold', '85'),
    '--checkpoint-interval', `${input('checkpoint-interval', '15')}s`,
    '--pressure-checkpoint-interval', `${input('pressure-checkpoint-interval', '4')}s`,
    '--retention-days', input('retention-days', '7'),
    '--kernel-log', input('kernel-log', 'auto'),
    '--artifact-prefix', input('artifact-prefix', 'ci-crashlytics')];
  if (input('upload', 'true') === 'true') args.push('--upload');

  const log = fs.openSync(path.join(dir, 'collector.stderr'), 'a');
  // The runtime token and results URL are only present in a JS action's env;
  // pass only what the collector needs, not the whole environment.
  const keep = ['PATH', 'HOME', 'RUNNER_TEMP', 'RUNNER_NAME', 'RUNNER_OS', 'RUNNER_ARCH', 'GITHUB_REPOSITORY', 'GITHUB_RUN_ID',
    'GITHUB_RUN_ATTEMPT', 'GITHUB_WORKFLOW', 'GITHUB_JOB', 'ACTIONS_RUNTIME_TOKEN', 'ACTIONS_RESULTS_URL',
    'RUNNER_TRACKING_ID']; // RUNNER_TRACKING_ID lets the runner clean the collector up at job end;
  const env = {};
  for (const k of keep) if (process.env[k]) env[k] = process.env[k];
  const child = spawn(bin, args, { detached: true, stdio: ['ignore', log, log], env });
  child.unref();
  appendFile('GITHUB_STATE', `pid=${child.pid}`);
  appendFile('GITHUB_STATE', `dir=${dir}`);
  appendFile('GITHUB_STATE', `bin=${bin}`);

  if (input('protect-collector', 'true') === 'true') {
    // Best effort: keep the tiny collector alive under OOM so it can record it.
    const r = spawnSync('sudo', ['-n', 'sh', '-c', `echo -900 > /proc/${child.pid}/oom_score_adj`], { stdio: 'ignore', timeout: 5000 });
    if (r.status !== 0) console.log('ci-crashlytics: could not adjust oom_score_adj (no passwordless sudo); continuing');
  }
  console.log(`ci-crashlytics: collector started (pid ${child.pid}, dir ${dir})`);
}

try { main(); } catch (e) { warn(`failed to start (build is not affected): ${e && e.message}`); }
