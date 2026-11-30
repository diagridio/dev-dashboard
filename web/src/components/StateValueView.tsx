import { useState } from 'react'
import { CodeBlock } from './CodeBlock'
import type { StateRecord } from '../types/state'

function pretty(value: string): string {
  try {
    return JSON.stringify(JSON.parse(value), null, 2)
  } catch {
    return value
  }
}

/**
 * An Actors.Next envelope record's value: the unwrapped JSON by default, the
 * stored text (envelope included) behind a Raw toggle. Copy always hands over
 * the stored bytes, as on every other record.
 */
export function StateValueView({ record }: { record: StateRecord }) {
  const [raw, setRaw] = useState(false)
  const stored = record.raw ?? record.value
  const truncated = raw ? record.rawTruncated : record.truncated
  return (
    <div data-testid="state-value">
      <div className="ctrlset statev-bar">
        <span className="chip">Actors.Next</span>
        <button
          type="button"
          className="btn ghost"
          aria-pressed={raw}
          onClick={() => setRaw((r) => !r)}
        >
          Raw
        </button>
      </div>
      <CodeBlock
        value={raw ? stored : pretty(record.value)}
        kind="json"
        wrap
        label={raw ? 'Raw value' : 'Value'}
        copyValue={stored}
        copyTitle="Copies the stored value, envelope included"
      />
      {truncated && (
        <div className="muted statev-note">
          truncated at 1 MB
        </div>
      )}
    </div>
  )
}
