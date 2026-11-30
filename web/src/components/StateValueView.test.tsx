import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, it, expect } from 'vitest'
import { StateValueView } from './StateValueView'
import type { StateRecord } from '../types/state'

const record = (over: Partial<StateRecord>): StateRecord => ({
  key: 'a||actors-next:T:x:n', appId: 'a', logicalKey: 'actors-next:T:x:n', kind: 'actor',
  value: '{"count":5}', encoding: 'text', size: 40, truncated: false,
  format: 'actors-next-envelope', raw: 'ENVELOPE', rawTruncated: false,
  ...over,
})

describe('StateValueView truncation note', () => {
  it('shows no note when nothing is truncated', () => {
    render(<StateValueView record={record({})} />)
    expect(screen.queryByText(/truncated at 1 MB/)).not.toBeInTheDocument()
  })

  it('notes a truncated unwrapped value', () => {
    render(<StateValueView record={record({ truncated: true })} />)
    expect(screen.getByText(/truncated at 1 MB/)).toBeInTheDocument()
  })

  it('notes a truncated raw value only on the Raw side', async () => {
    render(<StateValueView record={record({ rawTruncated: true })} />)
    expect(screen.queryByText(/truncated at 1 MB/)).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Raw' }))
    expect(screen.getByText(/truncated at 1 MB/)).toBeInTheDocument()
  })
})
