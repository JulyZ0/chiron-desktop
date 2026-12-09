'use strict'

const input = document.getElementById('qa-input')
const sendButton = document.getElementById('qa-send')

let submitting = false

function reset() {
  input.value = ''
  submitting = false
  input.focus()
}

function close() {
  window.quickAsk?.cancel?.()
}

function submit() {
  if (submitting) return
  const text = input.value.trim()
  if (!text) {
    close()
    return
  }
  submitting = true
  Promise.resolve(window.quickAsk?.submit?.(text))
    .then(result => {
      if (result && result.ok === false) {
        submitting = false
        input.focus()
      }
    })
    .catch(() => {
      submitting = false
      input.focus()
    })
}

input.addEventListener('keydown', event => {
  if (event.isComposing || event.keyCode === 229) return
  if (event.key === 'Enter' && !event.shiftKey) {
    event.preventDefault()
    submit()
    return
  }
  if (event.key === 'Escape') {
    event.preventDefault()
    close()
  }
})

sendButton.addEventListener('click', submit)

window.quickAsk?.onReset?.(reset)
reset()
