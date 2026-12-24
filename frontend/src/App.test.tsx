
import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { describe, expect, it } from 'vitest'
import App from './App'

describe('Application routing', () => {
    it('renders the home page', () => {
        render(
            <MemoryRouter initialEntries={['/']}>
                <App />
            </MemoryRouter>,
        )

        expect(screen.getByText('Tomato Live')).toBeInTheDocument()
    })

    it('renders the restaurant dashboard route', () => {
        render(
            <MemoryRouter initialEntries={['/restaurant']}>
                <App />
            </MemoryRouter>,
        )

        expect(screen.getByText('Restaurant Dashboard')).toBeInTheDocument()
    })

    it('renders the rider dashboard route', () => {
        render(
            <MemoryRouter initialEntries={['/rider']}>
                <App />
            </MemoryRouter>,
        )

        expect(screen.getByText('Rider Dashboard')).toBeInTheDocument()
    })
})
