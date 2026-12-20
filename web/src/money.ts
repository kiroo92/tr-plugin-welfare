export function units(value: string): bigint {
 if (!/^-?(0|[1-9][0-9]*)(\.[0-9]{1,8})?$/.test(value)) throw new Error('Invalid amount')
 const negative = value.startsWith('-')
 const [whole, fraction = ''] = value.replace('-', '').split('.')
 const result = BigInt(whole + fraction.padEnd(8, '0'))
 return negative ? -result : result
}

export function decimal(value: bigint): string {
 const absolute = value < 0n ? -value : value
 return (value < 0n ? '-' : '') + (absolute / 100000000n) + '.' + (absolute % 100000000n).toString().padStart(8, '0')
}

export function money(value: string, symbol = '$'): string {
 const amount = units(value)
 const absolute = amount < 0n ? -amount : amount
 const whole = (absolute / 100000000n).toString().replace(/\B(?=(\d{3})+(?!\d))/g, ',')
 let fraction = (absolute % 100000000n).toString().padStart(8, '0').replace(/0+$/, '')
 fraction = fraction.padEnd(2, '0')
 return (amount < 0n ? '-' : '') + symbol + whole + '.' + fraction
}
