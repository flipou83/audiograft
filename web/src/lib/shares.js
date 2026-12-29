// The least and the most bit rate of a picture, in % of the Remux, by resolution and codec.
//
// Where the advice comes from: the Encode Efficiency Index (profilarr.com/wiki/eei) sees nothing more to gain over 40 % for
// HEVC in 1080p and over 60 % in 4K. For the same picture AV1 needs about a quarter less than HEVC. H.264 needs more at low
// bit rates, and is close to HEVC over 40 % in 1080p. The least ones are a judgement: under them, the picture suffers.
export const K = 'preferences.video.remux_cap.shares.';
export const TABLE = [['2160p', '4K', 'HEVC', ['hevc', 'av1']], ['1080p', '1080p, 720p', 'H.264', ['h264', 'hevc', 'av1']]];
export const KEYS = TABLE.flatMap(([r, , , l]) => l.flatMap((c) => [K + r + '.' + c + '.min', K + r + '.' + c + '.max']));
// in the order of KEYS: 4K HEVC, 4K AV1, then 1080p H.264, HEVC, AV1
const set = (...l) => Object.fromEntries(KEYS.map((k, i) => [k, l[i]]));
export const ADVISED = set(30, 60, 20, 45, 35, 50, 20, 40, 15, 30);
export const FINEST = set(50, 80, 35, 60, 55, 80, 40, 60, 30, 45);
export const SMALL = set(15, 30, 10, 20, 20, 35, 10, 25, 10, 20);
