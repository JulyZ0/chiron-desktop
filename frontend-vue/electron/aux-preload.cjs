'use strict'
const { contextBridge, ipcRenderer } = require('electron')

const invoke = (channel, ...args) => ipcRenderer.invoke(channel, ...args)

contextBridge.exposeInMainWorld('chironDesktop', {
  isDesktop: true,
  auxPage: true,
  getAppInfo: () => invoke('desktop:get-app-info'),
  getDeviceSettings: () => invoke('desktop:get-device-settings'),
  setApiUrl: (url) => invoke('desktop:set-api-url', url),
  setMode: (mode) => invoke('desktop:set-mode', mode),
  testApiUrl: (url) => invoke('desktop:test-api-url', url),
  restart: () => invoke('desktop:restart'),
})
