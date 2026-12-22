<script setup lang="ts">
import { computed, reactive, ref } from "vue";
import type { NewZone, RecordInput } from "../api/types";
import { fullName, isReverse, nameFromMail, reverseZone } from "../lib/names";
import { UserError } from "../lib/task";
import AppDialog from "./AppDialog.vue";
import FormField from "./FormField.vue";

const props = defineProps<{ create: (zone: NewZone) => Promise<unknown> }>();
defineEmits<{ close: [] }>();

const form = reactive({
  kind: "forward",
  name: "",
  network: "",
  nameServer: "",
  address: "",
  mail: "",
});
const file = ref<File>(); // the zone file to import

/** The name of the zone, or why there is none. */
const zone = computed((): { name: string; error?: string } => {
  if (form.kind !== "reverse")
    return { name: form.name.trim().toLowerCase().replace(/\.$/, "") };
  try {
    return { name: reverseZone(form.network) };
  } catch (e) {
    if (!(e instanceof UserError)) throw e;
    return { name: "", error: e.message };
  }
});
const networkHint = computed(() =>
  zone.value.name ? `Name of the zone: ${zone.value.name}` : zone.value.error,
);

// BIND does not load a zone with a name server in it that has no address.
const server = computed(() => form.nameServer.trim());
const needsAddress = computed(
  () =>
    server.value !== "" &&
    zone.value.name !== "" &&
    `.${fullName(server.value, zone.value.name)}`
      .toLowerCase()
      .endsWith(`.${zone.value.name}.`),
);
// Nobody reads mail for hostmaster.2.0.192.in-addr.arpa.
const needsMail = computed(
  () => form.kind === "reverse" || isReverse(zone.value.name),
);

function pick(event: Event): void {
  const input = event.target;
  if (!(input instanceof HTMLInputElement)) return;
  file.value = input.files?.[0];
  // Zone files are often named after their zone.
  const name = file.value?.name.match(/^(.+)\.zone$/)?.[1];
  if (name && form.name === "") form.name = name;
}

const maxFileBytes = 1 << 20; // as bindholed takes

/** The text of a zone file, or why bindhole cannot take it. */
async function textOf(chosen: File): Promise<string> {
  if (chosen.size > maxFileBytes) {
    throw new UserError("The file is larger than 1 MiB.");
  }
  const bytes = await chosen.arrayBuffer();
  try {
    // Fatal, or a byte that is no UTF-8 would be changed without a word.
    return new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  } catch {
    throw new UserError("The file is not UTF-8 text.");
  }
}

async function submit(): Promise<void> {
  const { name, error } = zone.value;
  if (error) throw new UserError(error);
  if (form.kind === "file") {
    if (!file.value) throw new UserError("Choose a zone file.");
    await props.create({ name, file: await textOf(file.value) });
    return;
  }
  const records: RecordInput[] = [
    { name: "@", type: "NS", data: [server.value], ttl: null },
  ];
  if (needsAddress.value) {
    const address = form.address.trim();
    const type = address.includes(":") ? "AAAA" : "A";
    records.push({ name: server.value, type, data: [address], ttl: null });
  }
  const mail = form.mail.trim();
  await props.create({
    name,
    records,
    ...(mail && { soa: { rname: nameFromMail(mail) } }),
  });
}
</script>

<template>
  <AppDialog
    title="New zone"
    button="Create"
    :action="submit"
    @close="$emit('close')"
  >
    <fieldset class="flex flex-wrap gap-x-6 gap-y-2 text-sm">
      <legend class="sr-only">Kind of zone</legend>
      <label class="flex items-center gap-2">
        <input v-model="form.kind" type="radio" value="forward" />
        Names, like example.com
      </label>
      <label class="flex items-center gap-2">
        <input v-model="form.kind" type="radio" value="reverse" />
        Addresses (reverse zone)
      </label>
      <label class="flex items-center gap-2">
        <input v-model="form.kind" type="radio" value="file" />
        From a zone file
      </label>
    </fieldset>

    <FormField
      v-if="form.kind === 'file'"
      v-slot="field"
      label="Zone file"
      hint="bindhole takes its records, not its comments. Up to 1 MiB."
    >
      <input v-bind="field" type="file" class="input" required @change="pick" />
    </FormField>
    <FormField
      v-if="form.kind !== 'reverse'"
      v-slot="field"
      label="Name of the zone"
    >
      <input
        v-bind="field"
        v-model="form.name"
        class="input name"
        placeholder="example.com"
        required
        autofocus
        autocomplete="off"
        autocapitalize="none"
        spellcheck="false"
      />
    </FormField>
    <FormField v-else v-slot="field" label="Network" :hint="networkHint">
      <input
        v-bind="field"
        v-model="form.network"
        class="input name"
        placeholder="192.0.2.0/24"
        required
        autocomplete="off"
        autocapitalize="none"
        spellcheck="false"
      />
    </FormField>

    <FormField
      v-if="form.kind !== 'file'"
      v-slot="field"
      label="Name server"
      :hint="
        form.kind === 'forward'
          ? 'The name of this server. Either in the new zone, like ns1, or a full name with a dot at the end.'
          : 'The full name of this server, with a dot at the end.'
      "
    >
      <input
        v-bind="field"
        v-model="form.nameServer"
        class="input name"
        :placeholder="form.kind === 'forward' ? 'ns1' : 'ns1.example.com.'"
        required
        autocomplete="off"
        autocapitalize="none"
        spellcheck="false"
      />
    </FormField>
    <FormField
      v-if="form.kind !== 'file' && needsAddress"
      v-slot="field"
      label="Address of the name server"
      hint="IPv4 or IPv6. You can add more of them later."
    >
      <input
        v-bind="field"
        v-model="form.address"
        class="input name"
        placeholder="192.0.2.1"
        required
        autocomplete="off"
        autocapitalize="none"
        spellcheck="false"
      />
    </FormField>
    <FormField
      v-if="form.kind !== 'file'"
      v-slot="field"
      :label="
        needsMail
          ? 'Mail address of the admin'
          : 'Mail address of the admin (optional)'
      "
    >
      <input
        v-bind="field"
        v-model="form.mail"
        class="input name"
        :placeholder="`hostmaster@${needsMail ? 'example.com' : zone.name || 'example.com'}`"
        :required="needsMail"
        autocomplete="off"
        autocapitalize="none"
        spellcheck="false"
      />
    </FormField>
  </AppDialog>
</template>
