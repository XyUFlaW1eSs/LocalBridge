import { Component, type ComponentChildren } from 'preact';
import { t } from '../i18n/translations';
import type { Locale } from '../types';
import { Icon } from './Icons';

interface ViewErrorBoundaryProps {
  resetKey: string;
  locale: Locale;
  children?: ComponentChildren;
}

interface ViewErrorBoundaryState {
  hasError: boolean;
  errorMessage: string;
}

export class ViewErrorBoundary extends Component<ViewErrorBoundaryProps, ViewErrorBoundaryState> {
  state: ViewErrorBoundaryState = {
    hasError: false,
    errorMessage: '',
  };

  static getDerivedStateFromError(error: unknown): ViewErrorBoundaryState {
    return {
      hasError: true,
      errorMessage: error instanceof Error ? error.message : String(error),
    };
  }

  componentDidUpdate(prevProps: ViewErrorBoundaryProps) {
    if (prevProps.resetKey !== this.props.resetKey && this.state.hasError) {
      this.setState({ hasError: false, errorMessage: '' });
    }
  }

  render() {
    if (this.state.hasError) {
      return (
        <div class="glass-card view-error-card">
          <div class="view-error-icon">
            <Icon name="alert" className="icon-lg" />
          </div>
          <h2 class="panel-heading">{t(this.props.locale, 'viewCrashTitle')}</h2>
          {this.state.errorMessage && (
            <p class="view-error-detail">{this.state.errorMessage}</p>
          )}
          <button
            type="button"
            class="btn btn-primary btn-sm"
            onClick={() => this.setState({ hasError: false, errorMessage: '' })}
          >
            <Icon name="refresh" className="icon-xs" />
            <span>{t(this.props.locale, 'viewCrashRetry')}</span>
          </button>
        </div>
      );
    }
    return this.props.children;
  }
}
