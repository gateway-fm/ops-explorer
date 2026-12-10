/** URL parameter that carries a View-as session token across a reload. */
export const VIEW_AS_PARAM = 'as';

/**
 * The View-as token in `params`, or null when the parameter is absent or
 * empty. ImpersonationProvider never restores a session from an empty value,
 * so callers that hold reads back while a View-as URL is being restored must
 * treat an empty value as absent, or they wait forever.
 */
export function viewAsTokenFromParams(params: URLSearchParams): string | null {
  return params.get(VIEW_AS_PARAM) || null;
}
