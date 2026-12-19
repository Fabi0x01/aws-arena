import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import Header from "@cloudscape-design/components/header";
import SpaceBetween from "@cloudscape-design/components/space-between";

export function SessionExpired() {
  return (
    <Box margin="xxl">
      <Container header={<Header variant="h1">Session expired</Header>}>
        <SpaceBetween size="m">
          <Alert type="warning" header="This console URL is no longer active">
            The Arena session tied to this URL has been stopped or replaced. Return to the Arena Portal to start a fresh session.
          </Alert>
          <Button variant="primary" href="http://localhost:8080">
            Return to Arena
          </Button>
        </SpaceBetween>
      </Container>
    </Box>
  );
}
