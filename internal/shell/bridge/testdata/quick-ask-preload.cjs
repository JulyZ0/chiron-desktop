'use strict'
const { contextBridge, ipcRenderer } = require('electron')

contextBridge.exposeInMainWorld('quickAsk', {
  submit: text => ipcRenderer.invoke('desktop:quick-ask-submit', { text: String(text || '') }),
  cancel: () => ipcRenderer.send('desktop:quick-ask-cancel'),
  onReset: callback => {
    if (typeof callback !== 'function') return () => {}
    const handler = () => callback()
    ipcRenderer.on('desktop:quick-ask-reset', handler)
    return () => ipcRenderer.removeListener('desktop:quick-ask-reset', handler)
  },
})
