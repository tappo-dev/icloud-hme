import { fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import Dialog from './Dialog'

afterEach(() => document.querySelector('#opener')?.remove())

it('keeps a composing field focused across new callbacks; traps Tab and restores focus only on close', () => {
  const opener = document.createElement('button')
  opener.id = 'opener'
  document.body.append(opener)
  opener.focus()
  const draw = (open: boolean, close: () => void) => (
    <Dialog title="编辑" open={open} onClose={close}><input aria-label="一" /><input aria-label="二" /></Dialog>
  )
  const old = vi.fn(), latest = vi.fn()
  const view = render(draw(true, old))
  const first = screen.getByLabelText('一'), second = screen.getByLabelText('二')
  expect(first).toHaveFocus()
  second.focus()
  const blur = vi.fn()
  second.addEventListener('blur', blur)
  fireEvent.compositionStart(second)
  view.rerender(draw(true, latest))
  expect(second).toHaveFocus()
  expect(blur).not.toHaveBeenCalled()
  fireEvent.keyDown(second, { key: 'Escape', isComposing: true })
  expect(latest).not.toHaveBeenCalled()
  fireEvent.compositionEnd(second, { data: '中' })
  fireEvent.keyDown(second, { key: 'Tab' })
  expect(first).toHaveFocus()
  fireEvent.keyDown(first, { key: 'Tab', shiftKey: true })
  expect(second).toHaveFocus()
  fireEvent.keyDown(second, { key: 'Escape' })
  expect(latest).toHaveBeenCalledTimes(1)
  expect(old).not.toHaveBeenCalled()
  view.rerender(draw(false, latest))
  expect(opener).toHaveFocus()
})
