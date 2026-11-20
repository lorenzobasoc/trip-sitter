import { useState } from 'react'

export default function Cart({ items }: { items: { price: number }[] }) {
  const [total, setTotal] = useState<number | null>(null)

  async function pay() {
    const res = await fetch('/checkout', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ items }),
    })
    setTotal((await res.json()).total)
  }

  return (
    <div>
      <p>Articoli: {items.length}</p>
      <button onClick={pay}>Paga</button>
      {total !== null && <p>Totale: {total}</p>}
    </div>
  )
}
