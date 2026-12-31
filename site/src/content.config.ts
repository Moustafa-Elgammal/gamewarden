import { defineCollection } from 'astro:content';
import { docsLoader, i18nLoader } from '@astrojs/starlight/loaders';
import { z } from 'astro/zod';
import { docsSchema, i18nSchema } from '@astrojs/starlight/schema';

// sync-docs.mjs reads these from the first paragraph of a tutorial.
const tutorial = z.object({
  tutorial: z.object({ number: z.number(), minutes: z.number().optional(), verified: z.string().optional() }).optional(),
});

export const collections = {
  docs: defineCollection({ loader: docsLoader(), schema: docsSchema({ extend: tutorial }) }),
  i18n: defineCollection({ loader: i18nLoader(), schema: i18nSchema() }),
};
