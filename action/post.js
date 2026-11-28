// Stops the collector, waits for its final checkpoint and writes the report.
'use strict';
const { spawnSync } = require('child_process');
const fs = require('fs');
const path = require('path');

const warn = (m) => console.log(`::warning title=ci-crashlytics::${m}`);
const sleep = (ms) => Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);

function main() {
  const pid = parseInt(process.env.STATE_pid || '', 10);
  const dir = process.env.STATE_dir;
  const bin = process.env.STATE_bin;
  if (!dir || !bin) return console.log('ci-crashlytics: collector was not started; nothing to do');
  let alive = false;
  if (pid > 0) {
    try { process.kill(pid, 'SIGTERM'); alive = true; } catch (_) { warn('collector process was not running at post step (it may have been killed); using last saved data'); }
  }
  const done = path.join(dir, 'final.done');
  const deadline = Date.now() + 45000;
  while (alive && !fs.existsSync(done) && Date.now() < deadline) sleep(200);
  if (alive && !fs.existsSync(done)) warn('collector did not finish its final checkpoint in time');

  const text = spawnSync(bin, ['analyze', '--dir', dir, '--format', 'text'], { encoding: 'utf8', timeout: 30000 });
  if (text.stdout) console.log(text.stdout);
  if (text.status !== 0) warn(`analysis failed: ${text.stderr}`);
  if ((process.env['INPUT_SUMMARY'] || 'true') === 'true' && process.env.GITHUB_STEP_SUMMARY) {
    spawnSync(bin, ['analyze', '--dir', dir, '--format', 'markdown', '--out', process.env.GITHUB_STEP_SUMMARY], { timeout: 30000 });
  }
  try {
    const log = fs.readFileSync(path.join(dir, 'collector.log'), 'utf8').trim().split('\n');
    console.log('::group::ci-crashlytics collector log (last 20 lines)');
    console.log(log.slice(-20).join('\n'));
    console.log('::endgroup::');
  } catch (_) {}
}

try { main(); } catch (e) { warn(`post step failed (build is not affected): ${e && e.message}`); }
