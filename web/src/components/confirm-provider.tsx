'use client'

// 全域確認彈窗：取代 window.confirm，讓刪除／危險操作與站內 Modal 一致。
import { createContext, useCallback, useContext, useRef, useState, type ReactNode } from 'react'
import { Button } from '@heroui/react/button'
import { Modal } from '@heroui/react/modal'

export interface ConfirmOptions {
  title?: string
  message: ReactNode
  confirmLabel?: string
  cancelLabel?: string
  danger?: boolean
}

type ConfirmFn = (options: ConfirmOptions | string) => Promise<boolean>

const ConfirmContext = createContext<ConfirmFn | null>(null)

export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [options, setOptions] = useState<ConfirmOptions | null>(null)
  const resolver = useRef<((confirmed: boolean) => void) | null>(null)

  const confirm = useCallback<ConfirmFn>(input => {
    // 連續觸發時先結束前一個等待，避免 promise 永遠懸置。
    resolver.current?.(false)
    return new Promise<boolean>(resolve => {
      resolver.current = resolve
      setOptions(typeof input === 'string' ? { message: input } : input)
    })
  }, [])

  const settle = useCallback((confirmed: boolean) => {
    resolver.current?.(confirmed)
    resolver.current = null
    setOptions(null)
  }, [])

  return (
    <ConfirmContext.Provider value={confirm}>
      {children}
      <Modal.Root isOpen={options !== null} onOpenChange={open => { if (!open) settle(false) }}>
        <Modal.Backdrop>
          <Modal.Container size="sm" placement="center">
            <Modal.Dialog>
              <Modal.Header>
                <Modal.Heading>{options?.title ?? '確認操作'}</Modal.Heading>
              </Modal.Header>
              <Modal.Body>{options?.message}</Modal.Body>
              <Modal.Footer>
                <Button variant="secondary" onPress={() => settle(false)}>
                  {options?.cancelLabel ?? '取消'}
                </Button>
                <Button variant={options?.danger ? 'danger' : 'primary'} onPress={() => settle(true)}>
                  {options?.confirmLabel ?? '確定'}
                </Button>
              </Modal.Footer>
            </Modal.Dialog>
          </Modal.Container>
        </Modal.Backdrop>
      </Modal.Root>
    </ConfirmContext.Provider>
  )
}

export function useConfirm() {
  const confirm = useContext(ConfirmContext)
  if (!confirm) throw new Error('useConfirm 必須在 ConfirmProvider 內使用')
  return confirm
}
