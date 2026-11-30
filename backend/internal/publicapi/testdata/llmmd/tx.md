# Transaction 0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa

- **Status:** Success
- **Action:** Contract call, Token transfer
- **Block:** [120](https://explorer.example/block/120/llm.md)
- **Timestamp:** 2025-11-27 13:00:00 UTC
- **From:** [0x1111111111111111111111111111111111111111](https://explorer.example/address/0x1111111111111111111111111111111111111111/llm.md)
- **To:** [0x3333333333333333333333333333333333333333](https://explorer.example/address/0x3333333333333333333333333333333333333333/llm.md)
- **Value:** 1.5 tEX (1500000000000000000 wei)
- **Transaction fee:** 0.000042 tEX
- **Gas price:** 2000000000 wei
- **Gas limit:** 42000
- **Gas used:** 21000 (50.0% of limit)
- **Max fee per gas:** 3000000000 wei
- **Max priority fee per gas:** 1000000000 wei
- **Transaction type:** 2 (EIP-1559)
- **Nonce:** 7
- **Position in block:** 0
- **Method:** `0xa9059cbb` (function selector)

## Flow

The sender 0x1111…1111 called transfer on the TST\|X token, sending 1.5 tEX. It led to 1 token transfer and 1 event.

1. The sender 0x1111…1111 called transfer on the TST\|X token, sending 1.5 tEX
2. The sender 0x1111…1111 sent 2.5 TST\|X to 0x2222…2222

> No internal calls are recorded for this transaction: either it made none, or call tracing was off when its block was indexed. Events and token transfers are still shown.

## Token transfers (1)

| Token | From | To | Amount |
| --- | --- | --- | --- |
| [Test \[Token\](http://evil.example) \*bold\* (TST\|X)](https://explorer.example/token/0x3333333333333333333333333333333333333333/llm.md) | [0x1111111111111111111111111111111111111111](https://explorer.example/address/0x1111111111111111111111111111111111111111/llm.md) | [0x2222222222222222222222222222222222222222](https://explorer.example/address/0x2222222222222222222222222222222222222222/llm.md) | 2.5 TST\|X |

## Internal transactions (1)

| Type | From | To | Value | Error |
| --- | --- | --- | --- | --- |
| call | [0x3333333333333333333333333333333333333333](https://explorer.example/address/0x3333333333333333333333333333333333333333/llm.md) | [0x2222222222222222222222222222222222222222](https://explorer.example/address/0x2222222222222222222222222222222222222222/llm.md) | 0 tEX |  |

## Logs (1)

### Log 0

- **Address:** [0x3333333333333333333333333333333333333333](https://explorer.example/address/0x3333333333333333333333333333333333333333/llm.md)
- **Topics:** `0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef`
- **Data:** `0x2625a0`

## Input data

```
0xa9059cbb0000000000000000000000002222222222222222222222222222222222222222
```
