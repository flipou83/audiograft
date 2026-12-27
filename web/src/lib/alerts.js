// What asks for a look, and the card of the settings it belongs to: the figure on the icon of the settings is the sum of the
// figures on the cards. Only what still happens counts: a cause that failed nothing in the last 24 hours is over.
const CARD = { sab_gone: 'down', clients_failed: 'down', space: 'down', janitor_cause: 'down', no_source: 'pace', changed: 'pace', path_finished: 'door', path_stat: 'down' };
export const alertsOf = (doctor) => (doctor?.report?.findings ?? []).filter((f) => f.recent > 0).map((f) => ({ ...f, card: f.advice ? 'apps' : CARD[f.id] ?? (/^verify|^mkv|^ffprobe/.test(f.id) ? 'safe' : 'san') }));
