#!/usr/bin/env node
// examples/workflows/*.js の構文チェック。
// workflow スクリプトはランタイムが async 関数としてラップ実行するため、
// トップレベルの return が許可される。通常の `node --check` では検証できない。
// ここでは AsyncFunction の関数本体として構文だけをチェックする。
const fs = require('fs');

const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor;
const files = process.argv.slice(2);
if (files.length === 0) {
  console.error('usage: check-workflows.js <file.js> ...');
  process.exit(2);
}

let failed = 0;
for (const f of files) {
  const src = fs.readFileSync(f, 'utf8').replace(/^export\s+/m, '');
  try {
    // ランタイムが注入するグローバルを引数として与える
    new AsyncFunction('agent', 'parallel', 'pipeline', 'phase', 'log', 'args', 'budget', 'workflow', src);
    // meta の必須フィールドも確認する
    const m = src.match(/const\s+meta\s*=\s*(\{[\s\S]*?\n\})/);
    if (!m) throw new Error('Missing export const meta = {...}');
    const meta = new Function(`return ${m[1]}`)();
    for (const k of ['name', 'description']) {
      if (!meta[k]) throw new Error(`Missing meta.${k}`);
    }
    console.log(`OK   ${f} (${meta.name})`);
  } catch (e) {
    console.error(`FAIL ${f}: ${e.message}`);
    failed++;
  }
}
process.exit(failed ? 1 : 0);
