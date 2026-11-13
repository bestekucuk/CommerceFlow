import { Link } from "react-router-dom";
import { QuantityInput } from "../../components/QuantityInput";
import { useCart } from "../../hooks/useCart";
import { availabilityClass, availabilityLabel, availabilityOf, useSkuInfo } from "../../hooks/useSkuInfo";
import { formatMoney } from "../../lib/money";
import { appConfig } from "../../services/config";
import { MAX_QUANTITY } from "./cartStorage";

export function CartPage() {
  const cart = useCart();
  const info = useSkuInfo(cart.lines.map((l) => l.sku));

  if (cart.lines.length === 0) {
    return (
      <section aria-labelledby="cart-heading" className="panel empty-state">
        <div className="icon" aria-hidden="true">
          <svg viewBox="0 0 24 24" width="30" height="30" fill="none" stroke="currentColor" strokeWidth="1.8">
            <path d="M6 7h12l-1 13H7L6 7Z" strokeLinejoin="round" />
            <path d="M9 7a3 3 0 0 1 6 0" />
          </svg>
        </div>
        <h2 id="cart-heading">Your cart</h2>
        <p>Your cart is empty.</p>
        <Link to="/" className="button">
          Browse products
        </Link>
      </section>
    );
  }

  return (
    <section aria-labelledby="cart-heading">
      <h2 id="cart-heading">Your cart</h2>
      <p className="muted" style={{ marginTop: 0, marginBottom: "1.5rem" }}>
        {cart.count} {cart.count === 1 ? "item" : "items"}
      </p>
      <div className="two-col">
        <div className="panel">
          <ul className="cart-lines">
            {cart.lines.map((line) => {
              const price = info.prices.get(line.sku);
              const stock = info.stock.get(line.sku);
              const inputId = `cart-qty-${line.sku}`;
              return (
                <li key={line.sku} className="cart-line">
                  <div>
                    <p className="name">{line.sku}</p>
                    {info.isPending ? (
                      <p className="availability">…</p>
                    ) : (
                      <p className={availabilityClass(availabilityOf(stock))}>{availabilityLabel(stock)}</p>
                    )}
                    <button type="button" className="link" onClick={() => cart.remove(line.sku)}>
                      Remove <span className="visually-hidden">{line.sku}</span>
                    </button>
                  </div>
                  <div>
                    <label htmlFor={inputId} className="visually-hidden">
                      Quantity of {line.sku}
                    </label>
                    <QuantityInput
                      id={inputId}
                      value={line.quantity}
                      max={MAX_QUANTITY}
                      onChange={(quantity) => cart.setQuantity(line.sku, quantity)}
                    />
                  </div>
                  <div className="line-price">
                    <span>{price ? formatMoney(price.price, appConfig.locale) : "—"}</span>
                    <div className="muted small">each</div>
                  </div>
                </li>
              );
            })}
          </ul>
        </div>
        <aside className="panel sticky" aria-label="Next step">
          <h3>Ready to order?</h3>
          <p className="muted small" style={{ marginTop: 0 }}>
            Prices shown are current prices. The final total is confirmed at checkout.
          </p>
          <Link className="button accent block" to="/checkout">
            Go to checkout
          </Link>
          <p className="note">Guest checkout — no account needed.</p>
        </aside>
      </div>
    </section>
  );
}
