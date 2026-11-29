describe('Smoke', () => {
  it('loads homepage', () => {
    cy.visit('/');
    cy.contains('Latest Releases');
  });

  it('scenes filter menu a11y basics', () => {
    cy.visit('/scenes');
    cy.contains('Filters').click();
    cy.get('[role="dialog"][aria-modal="true"]').should('exist');
    cy.get('body').type('{esc}');
  });

  it('scene detail plays on first click', () => {
    cy.visit('/scenes');
    cy.get('a[href^="/scene/"]').first().click();
    cy.get('svg[aria-hidden="true"], .play-accent').should('exist');
    // Click the video player area which may have overlay elements
    cy.get('img[alt]').first().click({ force: true });
  });
});






