// 风格化对话框，替代原生 confirm()/alert()，与后台 shadcn 风格一致。
// 纯 DOM 实现，任何页面（含非 Vue 上下文）都能直接调用。

function buildModal({ title, message, buttons }) {
  const mask = document.createElement('div')
  mask.className = 'modal-mask'

  const modal = document.createElement('div')
  modal.className = 'modal confirm-modal'

  const h = document.createElement('h3')
  h.textContent = title
  modal.appendChild(h)

  const p = document.createElement('p')
  p.className = 'confirm-msg'
  p.textContent = message
  modal.appendChild(p)

  const actions = document.createElement('div')
  actions.className = 'actions'
  for (const b of buttons) actions.appendChild(b)
  modal.appendChild(actions)

  mask.appendChild(modal)
  return mask
}

// confirmDialog 居中确认框，返回 Promise<boolean>。
// 支持 danger: true 时确认键使用危险配色（删除类操作）。
export function confirmDialog(message, { title = '确认操作', okText = '确定', cancelText = '取消', danger = false } = {}) {
  return new Promise((resolve) => {
    const btnCancel = document.createElement('button')
    btnCancel.className = 'ghost'
    btnCancel.textContent = cancelText

    const btnOk = document.createElement('button')
    if (danger) btnOk.className = 'danger'
    btnOk.textContent = okText

    const mask = buildModal({ title, message, buttons: [btnCancel, btnOk] })

    const close = (val) => {
      document.removeEventListener('keydown', onKey)
      mask.remove()
      resolve(val)
    }
    const onKey = (e) => {
      if (e.key === 'Escape') close(false)
      // Enter 交由当前聚焦的按钮处理，聚焦「取消」时不能误确认。
    }

    btnCancel.addEventListener('click', () => close(false))
    btnOk.addEventListener('click', () => close(true))
    mask.addEventListener('click', (e) => {
      if (e.target === mask) close(false)
    })
    document.addEventListener('keydown', onKey)

    document.body.appendChild(mask)
    btnOk.focus()
  })
}

// alertDialog 只有一个确定键的提示框，用于跳转前必须让用户看到的消息。
export function alertDialog(message, { title = '提示', okText = '确定' } = {}) {
  return new Promise((resolve) => {
    const btnOk = document.createElement('button')
    btnOk.textContent = okText

    const mask = buildModal({ title, message, buttons: [btnOk] })

    const close = () => {
      document.removeEventListener('keydown', onKey)
      mask.remove()
      resolve()
    }
    const onKey = (e) => {
      if (e.key === 'Escape' || e.key === 'Enter') close()
    }

    btnOk.addEventListener('click', close)
    document.addEventListener('keydown', onKey)

    document.body.appendChild(mask)
    btnOk.focus()
  })
}

// 原生 dialog 能盖住分组等已打开的模态窗口。确认口令仅在本次请求使用。
export function requestPassword() {
  return new Promise((resolve) => {
    const modal = document.createElement('dialog')
    modal.className = 'modal confirm-modal'
    modal.style.color = 'var(--text)'
    const form = document.createElement('form')
    const heading = document.createElement('h3')
    heading.textContent = '请再次验证管理员身份'
    const input = document.createElement('input')
    input.type = 'password'
    input.placeholder = '管理员密码'
    input.autocomplete = 'current-password'
    input.required = true
    const actions = document.createElement('div')
    actions.className = 'actions'
    const cancel = document.createElement('button')
    cancel.type = 'button'
    cancel.textContent = '取消'
    cancel.className = 'ghost'
    const confirm = document.createElement('button')
    confirm.textContent = '验证并继续'
    form.append(heading, input, actions)
    actions.append(cancel, confirm)
    modal.append(form)
    const finish = (value) => {
      input.value = ''
      modal.close()
      modal.remove()
      resolve(value)
    }
    cancel.onclick = () => finish(null)
    modal.oncancel = (event) => { event.preventDefault(); finish(null) }
    form.onsubmit = (event) => { event.preventDefault(); finish(input.value) }
    document.body.append(modal)
    modal.showModal()
    input.focus()
  })
}
