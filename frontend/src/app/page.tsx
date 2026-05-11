'use client'

import { useState } from 'react'

interface ModelAnswer {
  role: string
  label: string
  model: string
  verdict: string // APPROVED | REJECTED | PENDING | ERROR
  content: string
  error: string
  latency_ms: number
}

interface ConsensusResult {
  verdict: string
  approved: number
  rejected: number
  pending: number
}

interface JudgeResult {
  model: string
  content: string
}

interface AskResponse {
  answers: ModelAnswer[]
  consensus: ConsensusResult | null
  judge: JudgeResult | null
}

const API_URL = process.env.NEXT_PUBLIC_API_URL ?? 'http://localhost:8080'

const UNIT_META: Record<string, { subtitle: string; personality: string }> = {
  melchior: {
    subtitle: 'MELCHIOR-1',
    personality: '科学者の人格',
  },
  balthasar: {
    subtitle: 'BALTHASAR-2',
    personality: '母の人格',
  },
  casper: {
    subtitle: 'CASPER-3',
    personality: '女性の人格',
  },
}

export default function Home() {
  const [prompt, setPrompt] = useState('')
  const [loading, setLoading] = useState(false)
  const [response, setResponse] = useState<AskResponse | null>(null)
  const [fetchError, setFetchError] = useState('')

  const handleSubmit = async () => {
    const trimmed = prompt.trim()
    if (!trimmed) return

    setLoading(true)
    setFetchError('')
    setResponse(null)

    try {
      const res = await fetch(`${API_URL}/api/ask`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ prompt: trimmed }),
      })

      if (!res.ok) {
        const err = await res.json().catch(() => ({ error: `HTTP ${res.status}` }))
        throw new Error(err.error ?? `HTTP ${res.status}`)
      }

      const data: AskResponse = await res.json()
      setResponse(data)
    } catch (e) {
      setFetchError(e instanceof Error ? e.message : 'Unknown error')
    } finally {
      setLoading(false)
    }
  }

  const handleKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') handleSubmit()
  }

  return (
    <div className="page">
      <header className="site-header">
        <div className="site-header-inner">
          <div className="logo-block">
            <span className="logo-nerv">NERV</span>
            <div className="logo-title-group">
              <h1 className="logo-title">MAGI SYSTEM</h1>
              <p className="logo-sub">MULTI-PURPOSE ARTIFICIAL INTELLIGENCE COMPUTER SYSTEM</p>
            </div>
          </div>
          <div className="status-lights">
            <span className="status-light active" />
            <span className="status-light active" />
            <span className="status-light active" />
          </div>
        </div>
      </header>

      <main className="main">
        {/* Input */}
        <section className="input-panel">
          <label className="input-label">INPUT QUERY</label>
          <textarea
            className="query-input"
            value={prompt}
            onChange={(e) => setPrompt(e.target.value)}
            onKeyDown={handleKeyDown}
            placeholder="質問・提案・判断要請を入力してください..."
            rows={3}
            disabled={loading}
          />
          <div className="input-footer">
            <span className="hint">Ctrl+Enter で送信</span>
            <button
              className="submit-btn"
              onClick={handleSubmit}
              disabled={loading || !prompt.trim()}
            >
              {loading ? (
                <><span className="btn-spinner" /> PROCESSING...</>
              ) : (
                'SUBMIT TO MAGI'
              )}
            </button>
          </div>
        </section>

        {fetchError && (
          <div className="global-error">
            <span className="error-tag">SYSTEM ERROR</span>
            {fetchError}
          </div>
        )}

        {/* Loading */}
        {loading && (
          <div className="loading-panel">
            <div className="loading-units">
              {['MELCHIOR-1', 'BALTHASAR-2', 'CASPER-3'].map((name) => (
                <div key={name} className="loading-unit">
                  <div className="loading-unit-ring" />
                  <span>{name}</span>
                </div>
              ))}
            </div>
            <p className="loading-text">各システムが独立審議中...</p>
          </div>
        )}

        {/* Results */}
        {response && (
          <div className="results">
            {/* Consensus header */}
            {response.consensus && (
              <ConsensusHeader consensus={response.consensus} />
            )}

            {/* Three MAGI panels */}
            <div className="magi-grid">
              {response.answers.map((a) => (
                <MagiPanel key={a.role} answer={a} />
              ))}
            </div>

            {/* Final Judge */}
            {response.judge && (
              <FinalJudge judge={response.judge} consensus={response.consensus} />
            )}
          </div>
        )}
      </main>

      <footer className="site-footer">
        GEHIRN / NERV — MAGI SYSTEM v1.0 — AUTHORIZED PERSONNEL ONLY
      </footer>
    </div>
  )
}

/* ── Sub-components ──────────────────────────── */

function ConsensusHeader({ consensus }: { consensus: ConsensusResult }) {
  const v = consensus.verdict
  return (
    <div className={`consensus-bar verdict-bg-${v.toLowerCase()}`}>
      <div className="consensus-votes">
        <VoteChip count={consensus.approved} verdict="APPROVED" />
        <VoteChip count={consensus.rejected} verdict="REJECTED" />
        <VoteChip count={consensus.pending} verdict="PENDING" />
      </div>
      <div className="consensus-label">
        <span className="consensus-label-text">MAGI CONSENSUS</span>
        <span className={`consensus-verdict verdict-text-${v.toLowerCase()}`}>{v}</span>
      </div>
    </div>
  )
}

function VoteChip({ count, verdict }: { count: number; verdict: string }) {
  return (
    <div className={`vote-chip vote-chip-${verdict.toLowerCase()}`}>
      <span className="vote-count">{count}</span>
      <span className="vote-label">{verdict}</span>
    </div>
  )
}

function MagiPanel({ answer }: { answer: ModelAnswer }) {
  const meta = UNIT_META[answer.role] ?? { subtitle: answer.label, personality: '' }
  const verdict = answer.verdict
  const isError = verdict === 'ERROR'

  return (
    <div className={`magi-panel magi-panel-${answer.role} ${isError ? 'magi-panel-error' : ''}`}>
      {/* Panel header */}
      <div className="magi-panel-header">
        <div className="magi-panel-id">
          <span className="magi-unit-name">{meta.subtitle}</span>
          <span className="magi-personality">{meta.personality}</span>
        </div>
        <div className="magi-model-id">{answer.model}</div>
      </div>

      {/* Verdict badge */}
      <div className={`verdict-badge verdict-badge-${verdict.toLowerCase()}`}>
        <VerdictIcon verdict={verdict} />
        <span className="verdict-text">{isError ? 'ERROR' : verdict}</span>
      </div>

      {/* Reasoning */}
      <div className="magi-reasoning">
        {isError ? (
          <p className="magi-error-text">{answer.error}</p>
        ) : (
          <p className="magi-content">{answer.content}</p>
        )}
      </div>

      {/* Panel footer */}
      {answer.latency_ms > 0 && (
        <div className="magi-panel-footer">
          <span className="latency-label">RESPONSE TIME</span>
          <span className="latency-value">{answer.latency_ms}ms</span>
        </div>
      )}
    </div>
  )
}

function VerdictIcon({ verdict }: { verdict: string }) {
  switch (verdict) {
    case 'APPROVED': return <span className="verdict-icon">▲</span>
    case 'REJECTED': return <span className="verdict-icon">▼</span>
    case 'PENDING':  return <span className="verdict-icon">◆</span>
    default:         return <span className="verdict-icon">✕</span>
  }
}

function FinalJudge({
  judge,
  consensus,
}: {
  judge: JudgeResult
  consensus: ConsensusResult | null
}) {
  const verdict = consensus?.verdict ?? 'PENDING'
  const lines = judge.content.split('\n')

  return (
    <div className={`final-judge verdict-border-${verdict.toLowerCase()}`}>
      <div className="final-judge-header">
        <span className="final-judge-tag">FINAL JUDGMENT</span>
        {consensus && (
          <span className={`final-verdict-badge verdict-text-${verdict.toLowerCase()}`}>
            {verdict}
          </span>
        )}
        <span className="final-judge-model">{judge.model}</span>
      </div>
      <div className="final-judge-body">
        {lines.map((line, i) => {
          if (line.startsWith('## ')) {
            return <h3 key={i} className="judge-h3">{line.replace('## ', '')}</h3>
          }
          if (line.trim() === '') return <div key={i} className="judge-spacer" />
          return <p key={i} className="judge-p">{line}</p>
        })}
      </div>
    </div>
  )
}
