/** Looks up a name that came from outside. map[name] alone also finds what every object has, like constructor. */
export const own = <T>(map: Record<string, T>, name: string): T | undefined => (Object.hasOwn(map, name) ? map[name] : undefined);
