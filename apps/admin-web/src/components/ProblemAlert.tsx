import { ApiError } from "../services/api/http";

type ProblemAlertProps = {
  error: unknown;
  /** Shown before the service's own message. */
  context?: string;
};

export function describeError(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.status === 401) return "Your session has ended. Sign in again, then retry.";
    const title = error.problem?.title;
    const detail = error.problem?.detail;
    const text = [title, detail].filter((part): part is string => !!part).join(": ");
    return text ? `${text} (HTTP ${error.status})` : `The service answered HTTP ${error.status}.`;
  }
  if (error instanceof Error) return `The service could not be reached: ${error.message}`;
  return "Unexpected error.";
}

export function ProblemAlert({ error, context }: ProblemAlertProps) {
  const correlationId = error instanceof ApiError ? error.problem?.correlationId : undefined;
  return (
    <div role="alert" className="alert alert-error">
      {context && <strong>{context} </strong>}
      {describeError(error)}
      {correlationId && <div className="muted">Correlation id: {correlationId}</div>}
    </div>
  );
}
