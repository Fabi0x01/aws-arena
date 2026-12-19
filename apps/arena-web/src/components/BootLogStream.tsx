import Container from "@cloudscape-design/components/container";
import Header from "@cloudscape-design/components/header";
import Box from "@cloudscape-design/components/box";

export function BootLogStream({ events }: { events: { step: string; message: string }[] }) {
  if (events.length === 0) return null;
  return (
    <Container header={<Header variant="h3">Provisioning Log</Header>}>
      <Box fontSize="body-s">
        <div style={{ fontFamily: "monospace" }}>
          {events.map((ev, i) => (
            <div key={i}>
              [{ev.step}] {ev.message}
            </div>
          ))}
        </div>
      </Box>
    </Container>
  );
}
