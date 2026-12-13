export const meta = {
  name: 'onboarding',
  description: 'Map an unfamiliar codebase: scout subsystems, deep-read each in parallel, synthesize an architecture guide',
  whenToUse: '初めて扱うコードベースの全体像を把握したいとき。args に注目したいテーマを渡せる（例: "認証まわりを重点的に"）。メインの会話には調査結果の要約だけを返す。',
  phases: [
    { title: 'Scout', detail: '調査対象のサブシステムを特定' },
    { title: 'Deep-read', detail: '各サブシステムを並行して調査' },
    { title: 'Synthesize', detail: '調査結果をガイドにまとめる' },
  ],
}

const FOCUS = typeof args === 'string' && args.trim() ? `特に注目するテーマ: ${args.trim()}` : ''

const AREAS = {
  type: 'object',
  required: ['areas'],
  properties: {
    areas: {
      type: 'array',
      items: {
        type: 'object',
        required: ['name', 'paths', 'question'],
        properties: {
          name: { type: 'string' },
          paths: { type: 'array', items: { type: 'string' } },
          question: { type: 'string', description: 'この領域で確認すること' },
        },
      },
    },
  },
}

phase('Scout')
const scout = await agent(
  'このリポジトリの構造を素早く調査し、調査対象を 3〜8 個のサブシステムに分ける。' +
    'ディレクトリ構成・ビルド設定・README から判断し、各領域に「確認するファイルのパス」と「調査項目」を付ける。' +
    FOCUS,
  { agentType: 'Explore', schema: AREAS }
)

phase('Deep-read')
log(`${scout.areas.length} 領域を並行して調査`)
// Synthesize は全領域の結果を突き合わせるため、parallel で全件の完了を待つ。
const reads = await parallel(
  scout.areas.map((a) => () =>
    agent(
      `サブシステム「${a.name}」を詳しく調査する。対象パス: ${a.paths.join(', ')}\n` +
        `調査項目: ${a.question}\n${FOCUS}\n` +
        '役割、主なエントリーポイント（file:line）、他の領域との依存関係、注意点や暗黙の前提を報告する。',
      { agentType: 'Explore', label: `read:${a.name}`, phase: 'Deep-read' }
    ).then((r) => ({ name: a.name, summary: r }))
  )
)

phase('Synthesize')
const found = reads.filter(Boolean)
const guide = await agent(
  '各サブシステムの調査結果を基に、新しいメンバー向けのアーキテクチャガイドを Markdown で作成する。' +
    '全体像、データと制御の流れ、各領域の要点、最初に読むファイルの順にまとめる。重複は削り、矛盾があれば明記する。\n\n' +
    found.map((r) => `## ${r.name}\n${r.summary}`).join('\n\n'),
  { phase: 'Synthesize' }
)

return { areas: found.map((r) => r.name), guide }
