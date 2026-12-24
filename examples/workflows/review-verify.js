export const meta = {
  name: 'review-verify',
  description: '今の差分を複数の観点でレビューし、重要な指摘はそれぞれ反例を探して確かめる',
  whenToUse: 'コミットや PR 作成前の最終確認、コードレビューの依頼に使う。args で差分の範囲を指定できる（例: "origin/main..HEAD"。省略時は未コミットの変更）。',
  phases: [
    { title: 'Review', detail: 'バグ、セキュリティ、簡素化の観点で並行してレビュー' },
    { title: 'Verify', detail: '重大度が medium 以上の指摘について反例を探して検証' },
  ],
}

// diff 範囲。省略時は「未コミットの変更（staged + unstaged）」を見る。
const RANGE = typeof args === 'string' && args.trim() ? args.trim() : ''
const DIFF_CMD = RANGE ? `git diff ${RANGE}` : 'git diff HEAD'

const FINDINGS = {
  type: 'object',
  required: ['findings'],
  properties: {
    findings: {
      type: 'array',
      items: {
        type: 'object',
        required: ['title', 'file', 'severity', 'detail'],
        properties: {
          title: { type: 'string' },
          file: { type: 'string' },
          line: { type: 'number' },
          severity: { type: 'string', enum: ['high', 'medium', 'low'] },
          detail: { type: 'string' },
        },
      },
    },
  },
}

const VERDICT = {
  type: 'object',
  required: ['isReal', 'reason'],
  properties: {
    isReal: { type: 'boolean' },
    reason: { type: 'string' },
  },
}

// 観点を分けるのは、1 つのレビューに全部頼むと浅く広くなるため。
// 各レビューが終わり次第、ほかの完了を待たずに Verify を開始する。
const DIMENSIONS = [
  {
    key: 'bugs',
    prompt:
      '次の点に絞って不具合を確認する。 境界条件、null/undefined、エラーパス、並行性、オフバイワン。スタイルや好みは対象外。',
  },
  {
    key: 'security',
    prompt:
      '次のセキュリティ上の問題に絞って確認する。 入力検証の欠如、インジェクション、機密情報のハードコードやログへの出力、権限・パスの扱い。',
  },
  {
    key: 'simplify',
    prompt:
      'コードを簡潔にできる箇所を探す。 重複、既存の関数で代替できる処理、不要な複雑さ、デッドコード。動くものを壊す提案はしない。',
  },
]

const results = await pipeline(
  DIMENSIONS,
  (d) =>
    agent(
      `\`${DIFF_CMD}\` を実行して変更内容をレビューする。観点: ${d.prompt}\n` +
        'リポジトリの直下に REVIEW.md があれば、その基準で重大度と報告の範囲を決める。' +
        '根拠が明確な指摘だけを findings に含める。指摘がなければ空配列を返す。',
      { label: `review:${d.key}`, phase: 'Review', schema: FINDINGS }
    ),
  (review, d) => {
    const found = (review && review.findings) || []
    const significant = found.filter((f) => f.severity !== 'low')
    const low = found
      .filter((f) => f.severity === 'low')
      .map((f) => ({ ...f, dimension: d.key }))
    log(`review:${d.key} — ${found.length} 件（うち検証対象 ${significant.length} 件）`)
    return parallel(
      significant.map((f) => () =>
        agent(
          `次のレビュー指摘が正しいか検証する。対象ファイルと周辺コードを読み、指摘が当てはまらない可能性も調べる。\n` +
            `指摘: [${f.severity}] ${f.title} (${f.file}${f.line ? ':' + f.line : ''})\n詳細: ${f.detail}\n` +
            '問題を確認できた場合のみ isReal=true とする。指摘が誤っていた場合や判断できない場合は isReal=false とする。',
          { label: `verify:${f.file}`, phase: 'Verify', schema: VERDICT }
        ).then((v) => ({ ...f, dimension: d.key, verdict: v }))
      )
    ).then((verified) => ({ verified: verified.filter(Boolean), low }))
  }
)

const all = results.filter(Boolean)
const confirmed = all.flatMap((r) => r.verified).filter((f) => f.verdict && f.verdict.isReal)
const rejected = all.flatMap((r) => r.verified).filter((f) => !f.verdict || !f.verdict.isReal)
const lowNotes = all.flatMap((r) => r.low)

log(`確定 ${confirmed.length} 件 / 未確認または誤検出 ${rejected.length} 件 / low ${lowNotes.length} 件`)

return {
  range: RANGE || '(uncommitted changes)',
  confirmed,
  rejectedAsFalsePositive: rejected.map((f) => ({ title: f.title, file: f.file, reason: f.verdict && f.verdict.reason })),
  lowSeverityNotes: lowNotes,
}
