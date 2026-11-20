import { configureMock, HostRequestError } from '@tokenflux/tokenrouter-plugin-sdk/dev'
import './dev.css'

configureMock(async (method, path, options) => {
 const query = new URLSearchParams(options?.query)
 const response = await fetch('/__welfare_api' + path + (query.size ? '?' + query.toString() : ''), {
  method,
  headers: options?.body === undefined ? {} : { 'Content-Type': 'application/json' },
  body: options?.body === undefined ? undefined : JSON.stringify(options.body),
  signal: options?.signal,
 })
 const result = await response.json()
 if (!response.ok) throw new HostRequestError('Welfare API request failed', response.status, result.code || 'REQUEST_FAILED')
 return result
})
