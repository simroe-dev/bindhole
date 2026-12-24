<script setup lang="ts">
import { computed, onMounted, reactive, ref } from "vue";

import { api, type ZoneApi } from "../api";
import type { NewZone, RecordInput } from "../api/types";
import {
  fullName,
  isReverse,
  mailFromName,
  nameFromMail,
  reverseZone,
} from "../lib/names";
import { useLoad, UserError } from "../lib/task";
import AppDialog from "./AppDialog.vue";
import FormField from "./FormField.vue";

const props = defineProps<{
  create: (zone: NewZone, via: ZoneApi) => Promise<unknown>;
}>();
defineEmits<{ close: [] }>();

// What bindholed gives a zone where the form says nothing. Without it, the form
// asks for everything, so a failure needs no message.
const { data: defaults, load: loadDefaults } = useLoad(api.getZoneDefaults);
onMounted(loadDefaults);
const usualServers = computed(() => defaults.value?.name_servers ?? []);
const usualMail = computed(() => mailFromName(defaults.value?.rname ?? ""));

const form = reactive({
  kind: "forward",
  name: "",
  network: "",
  nameServer: "",
  mail: "",
});
const addresses = reactive<Record<string, string>>({}); // of name servers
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

const server = computed(() => form.nameServer.trim());
const isInZone = (name: string): boolean =>
  `.${fullName(name, zone.value.name)}`
    .toLowerCase()
    .endsWith(`.${zone.value.name}.`);
const serverHint = computed(() => {
  if (usualServers.value.length > 0) {
    return `Empty for those from Settings: ${usualServers.value.join(", ")}`;
  }
  return form.kind === "forward"
    ? "The name of this server. Either in the new zone, like ns1, or a full name with a dot at the end."
    : "The full name of this server, with a dot at the end.";
});
// BIND does not load a zone with a name server in it that has no address.
const needingAddress = computed(() => {
  const servers = server.value ? [server.value] : usualServers.value;
  return zone.value.name ? servers.filter(isInZone) : [];
});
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

// The name server, unless bindholed adds the usual ones, and their addresses.
function firstRecords(): RecordInput[] {
  const records: RecordInput[] = server.value
    ? [{ name: "@", type: "NS", data: [server.value], ttl: null }]
    : [];
  for (const name of needingAddress.value) {
    const address = (addresses[name] ?? "").trim();
    const type = address.includes(":") ? "AAAA" : "A";
    records.push({ name, type, data: [address], ttl: null });
  }
  return records;
}

async function submit(via: ZoneApi): Promise<void> {
  const { name, error } = zone.value;
  if (error) throw new UserError(error);
  if (form.kind === "file") {
    if (!file.value) throw new UserError("Choose a zone file.");
    await props.create({ name, file: await textOf(file.value) }, via);
    return;
  }
  const mail = form.mail.trim();
  const soa = mail && { soa: { rname: nameFromMail(mail) } };
  await props.create({ name, records: firstRecords(), ...soa }, via);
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
      :hint="serverHint"
    >
      <input
        v-bind="field"
        v-model="form.nameServer"
        class="input name"
        :placeholder="form.kind === 'forward' ? 'ns1' : 'ns1.example.com.'"
        :required="usualServers.length === 0"
        autocomplete="off"
        autocapitalize="none"
        spellcheck="false"
      />
    </FormField>
    <FormField
      v-for="name in form.kind === 'file' ? [] : needingAddress"
      :key="name"
      v-slot="field"
      :label="
        needingAddress.length > 1
          ? `Address of ${name}`
          : 'Address of the name server'
      "
      hint="IPv4 or IPv6. You can add more of them later."
    >
      <input
        v-bind="field"
        v-model="addresses[name]"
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
        needsMail && !usualMail
          ? 'Mail address of the admin'
          : 'Mail address of the admin (optional)'
      "
    >
      <input
        v-bind="field"
        v-model="form.mail"
        class="input name"
        :placeholder="
          usualMail ||
          `hostmaster@${needsMail ? 'example.com' : zone.name || 'example.com'}`
        "
        :required="needsMail && !usualMail"
        autocomplete="off"
        autocapitalize="none"
        spellcheck="false"
      />
    </FormField>
  </AppDialog>
</template>
