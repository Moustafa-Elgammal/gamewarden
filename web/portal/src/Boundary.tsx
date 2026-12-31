import { Component, type ReactNode } from 'react';

interface Props { what: string; at?: string; children: ReactNode }

/**
 * Keeps a part of the page that fails, for example on a strange answer from a gateway, from emptying all of
 * it. It tries again when at changes.
 */
export class Boundary extends Component<Props, { failed: boolean }> {
  override state = { failed: false };
  static getDerivedStateFromError() { return { failed: true }; }
  override componentDidUpdate(before: Props) {
    if (this.state.failed && before.at !== this.props.at) this.setState({ failed: false });
  }
  override render() {
    return this.state.failed
      ? <p className="problem" role="alert">{this.props.what} cannot be shown. The game’s gateway may have sent something unexpected.</p>
      : this.props.children;
  }
}
