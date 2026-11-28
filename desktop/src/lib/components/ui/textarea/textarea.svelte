<script lang="ts">
	import { cn, type WithElementRef, type WithoutChildren } from "#lib/utils.ts";
	import type { HTMLTextareaAttributes } from "svelte/elements";

	let {
		ref = $bindable(null),
		value = $bindable(),
		class: className,
		"data-slot": dataSlot = "textarea",
		...restProps
	}: WithoutChildren<WithElementRef<HTMLTextareaAttributes>> = $props();
</script>

<textarea
	bind:this={ref}
	data-slot={dataSlot}
	class={cn(
		"flex field-sizing-content min-h-16 w-full resize-none rounded-md border border-input bg-bg0/80 px-2.5 py-2 text-sm leading-[1.55] text-fg transition-[color,background-color,border-color] outline-none placeholder:text-fg3 hover:border-line3 focus-visible:border-ring focus-visible:bg-bg1 aria-invalid:border-destructive disabled:cursor-not-allowed disabled:opacity-50",
		className
	)}
	bind:value
	{...restProps}></textarea>
