type ConflictNoticeProps = {
  what: string;
  attempted: string;
  onReload: () => void;
  reloading: boolean;
};

/** Shown on 412/428: someone else changed the entity (or our version was missing). */
export function ConflictNotice({ what, attempted, onReload, reloading }: ConflictNoticeProps) {
  return (
    <div role="alert" className="alert alert-warning">
      <p>
        The {what} was changed by someone else since you loaded it, so your change ({attempted}) was not saved.
        Reload the current value, check it, and apply your change again.
      </p>
      <button type="button" onClick={onReload} disabled={reloading}>
        {reloading ? "Reloading…" : `Reload current ${what}`}
      </button>
    </div>
  );
}
