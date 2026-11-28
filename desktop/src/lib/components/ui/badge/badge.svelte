<script lang="ts" module>
	import { type VariantProps, tv } from "tailwind-variants";

	export const badgeVariants = tv({
		base: "group/badge inline-flex h-5 w-fit shrink-0 items-center justify-center gap-1 overflow-hidden rounded-full border border-transparent px-2 text-2xs font-medium whitespace-nowrap transition-colors aria-invalid:border-destructive [&>svg]:pointer-events-none [&>svg]:size-3!",
		variants: {
			variant: {
				default: "border-line2/70 bg-bg3 text-fg2 [a]:hover:text-fg",
				ok: "border-ok/25 bg-ok-12 text-ok",
				warn: "border-warn/25 bg-warn-12 text-warn",
				secondary: "border-line bg-bg2 text-fg2 [a]:hover:text-fg",
				destructive: "border-danger/25 bg-danger-12 text-danger",
				outline: "border-line2 text-fg2 [a]:hover:border-line3 [a]:hover:text-fg",
				ghost: "text-fg2 [a]:hover:bg-bg2",
				link: "text-fg underline-offset-4 hover:underline",
			},
		},
		defaultVariants: {
			variant: "default",
		},
	});

	export type BadgeVariant = VariantProps<typeof badgeVariants>["variant"];
</script>

<script lang="ts">
	import { cn, type WithElementRef } from "#lib/utils.ts";
	import type { HTMLAnchorAttributes } from "svelte/elements";

	let {
		ref = $bindable(null),
		href,
		class: className,
		variant = "default",
		children,
		...restProps
	}: WithElementRef<HTMLAnchorAttributes> & {
		variant?: BadgeVariant;
	} = $props();
</script>

<svelte:element
	this={href ? "a" : "span"}
	bind:this={ref}
	data-slot="badge"
	{href}
	class={cn(badgeVariants({ variant }), className)}
	{...restProps}
>
	{@render children?.()}
</svelte:element>
